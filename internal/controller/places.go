package controller

import (
	"cmp"
	"maps"
	"slices"
	"strconv"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	"github.com/Toastyice/ffkube/api/v1alpha1"
)

// Conversions on one node have different slots: 0, 1 and so on. The scheduler can keep
// two pods with the same label apart, but it cannot count to three.
const (
	labelSlot = v1alpha1.Group + "/slot"
	// labelMaxConversions is set by users, on nodes.
	labelMaxConversions = v1alpha1.Group + "/max-conversions"
)

// wholeNode is the slot of a conversion that version 0.2.0 or older started. It
// tolerates no other one on its node.
const wholeNode int64 = -1

func slotOf(labels map[string]string) int64 {
	if slot, err := strconv.ParseInt(labels[labelSlot], 10, 64); err == nil && slot >= 0 {
		return slot
	}
	return wholeNode
}

// perNode is how many conversions a node without a label of its own takes.
func (o *Options) perNode() int64 { return max(1, int64(o.PerNode)) }

// maxConversions returns how many conversions may run on a node at the same time. With a
// label that is not a number it is none, because the scheduler reads it the same way.
func (o *Options) maxConversions(n *corev1.Node) int64 {
	label, ok := n.Labels[labelMaxConversions]
	if !ok {
		return o.perNode()
	}
	limit, err := strconv.ParseInt(label, 10, 64)
	if err != nil {
		return 0
	}
	return max(0, limit)
}

// place is a node and what its conversions leave for others.
type place struct {
	node  *corev1.Node
	limit int64
	slots map[int64]bool      // taken
	left  corev1.ResourceList // knows nothing about pods of others
	// held is set if the node must become emptier for a file that needs more of it.
	held bool
}

// open reports whether the node takes one more conversion, if that is small enough.
func (p *place) open() bool {
	return !p.held && !p.slots[wholeNode] && int64(len(p.slots)) < p.limit
}

// slot returns the lowest that is free.
func (p *place) slot() int64 {
	var slot int64
	for p.slots[slot] {
		slot++
	}
	return slot
}

func (p *place) take(slot int64, needs corev1.ResourceList) {
	p.slots[slot] = true
	for name, need := range needs {
		left := p.left[name].DeepCopy()
		left.Sub(need)
		p.left[name] = left
	}
}

// places returns the usable nodes without what the conversions on them take, and without
// what each Job needs that has not been given a node yet.
//
// Jobs that are stuck have a pod that waits for a slot that is free nowhere, although
// another slot is. That happens if a large node is drained, or if its limit becomes lower.
func (o *Options) places(nodes []corev1.Node, jobs []batchv1.Job, pods []corev1.Pod) (all []*place, stuck []*batchv1.Job) {
	byName := map[string]*place{}
	for i := range nodes {
		if n := &nodes[i]; nodeUsable(n) {
			p := &place{node: n, limit: o.maxConversions(n), slots: map[int64]bool{}, left: corev1.ResourceList{}}
			maps.Copy(p.left, n.Status.Allocatable)
			all = append(all, p)
			byName[n.Name] = p
		}
	}
	placed, waits := map[types.UID]bool{}, map[types.UID]bool{}
	for _, pod := range pods {
		if pod.Status.Phase == corev1.PodSucceeded || pod.Status.Phase == corev1.PodFailed {
			continue
		}
		for _, owner := range pod.OwnerReferences {
			if pod.Spec.NodeName != "" {
				placed[owner.UID] = true
			} else if pod.DeletionTimestamp.IsZero() {
				waits[owner.UID] = true
			}
		}
		if p := byName[pod.Spec.NodeName]; p != nil {
			p.take(slotOf(pod.Labels), podNeeds(&pod.Spec))
		}
	}
	var tooLarge []*batchv1.Job
	for i := range jobs {
		job := &jobs[i]
		if jobFinished(job) != nil || placed[job.UID] {
			continue
		}
		// Without a waiting pod, the last one may just have ended, and Kubernetes has not
		// marked the Job as finished yet. Removing it now would lose the result.
		waiting := waits[job.UID] && job.DeletionTimestamp.IsZero()
		if waiting && o.outdated(job) {
			stuck = append(stuck, job)
			continue
		}
		slot, needs := slotOf(job.Spec.Template.Labels), podNeeds(&job.Spec.Template.Spec)
		free := func(p *place) bool {
			return p.open() && slot < p.limit && !p.slots[slot] && (slot != wholeNode || len(p.slots) == 0)
		}
		if p := best(all, func(p *place) bool { return free(p) && fits(p.left, needs) }); p != nil {
			p.take(slot, needs)
		} else if waiting && !slices.ContainsFunc(all, free) &&
			slices.ContainsFunc(all, func(p *place) bool { return p.open() && fits(p.left, needs) }) {
			stuck = append(stuck, job)
		} else if waiting {
			tooLarge = append(tooLarge, job)
		}
	}
	// Last, because a node that is held looks full to the Jobs above.
	for _, job := range tooLarge {
		slot := slotOf(job.Spec.Template.Labels)
		hold(all, podNeeds(&job.Spec.Template.Spec), func(p *place) bool { return slot < p.limit })
	}
	return all, stuck
}

// outdated reports whether --per-node has changed so that the scheduler would use other
// nodes for this Job than the queue. The rule in a Job cannot be changed.
func (o *Options) outdated(job *batchv1.Job) bool {
	slot := slotOf(job.Spec.Template.Labels)
	if slot == wholeNode {
		return false
	}
	unlabelled := false
	if a := job.Spec.Template.Spec.Affinity; a != nil && a.NodeAffinity != nil && a.NodeAffinity.RequiredDuringSchedulingIgnoredDuringExecution != nil {
		for _, term := range a.NodeAffinity.RequiredDuringSchedulingIgnoredDuringExecution.NodeSelectorTerms {
			unlabelled = unlabelled || slices.ContainsFunc(term.MatchExpressions, func(r corev1.NodeSelectorRequirement) bool {
				return r.Key == labelMaxConversions && r.Operator == corev1.NodeSelectorOpDoesNotExist
			})
		}
	}
	return unlabelled != (slot < o.perNode())
}

// podNeeds returns what a pod requests. Containers of init run before the main one, so the
// larger one counts.
func podNeeds(pod *corev1.PodSpec) corev1.ResourceList {
	out := corev1.ResourceList{}
	for _, c := range slices.Concat(pod.InitContainers, pod.Containers) {
		for name, need := range c.Resources.Requests {
			if need.Cmp(out[name]) > 0 {
				out[name] = need
			}
		}
	}
	return out
}

// best returns the node with the fewest conversions, because they share its CPU. Among
// those it is the smallest: larger ones stay free for files that need them.
func best(all []*place, ok func(*place) bool) *place {
	var best *place
	for _, p := range all {
		if !ok(p) {
			continue
		}
		if best == nil || cmp.Or(cmp.Compare(len(p.slots), len(best.slots)),
			p.node.Status.Allocatable.Memory().Cmp(*best.node.Status.Allocatable.Memory()),
			p.node.Status.Allocatable.Cpu().Cmp(*best.node.Status.Allocatable.Cpu())) < 0 {
			best = p
		}
	}
	return best
}

// placeFor returns where a conversion can start now, or nil. If only other conversions are
// in its way, one node gets no new ones until it fits. Otherwise small files, which start
// whenever one ends, would keep a large one waiting for ever.
func placeFor(all []*place, needs corev1.ResourceList) *place {
	if p := best(all, func(p *place) bool { return p.open() && fits(p.left, needs) }); p != nil {
		return p
	}
	hold(all, needs, func(*place) bool { return true })
	return nil
}

func hold(all []*place, needs corev1.ResourceList, ok func(*place) bool) {
	large := func(p *place) bool { return ok(p) && fits(p.node.Status.Allocatable, needs) }
	if slices.ContainsFunc(all, func(p *place) bool { return p.held && large(p) }) {
		return // one node is enough
	}
	if p := best(all, func(p *place) bool { return p.open() && large(p) }); p != nil {
		p.held = true
	}
}

func anyOpen(all []*place) bool { return slices.ContainsFunc(all, (*place).open) }

// assign gives the Job its slot. The scheduler still chooses the node, because only it
// knows what other pods use, but it prefers the one that the queue counts on.
func (o *Options) assign(job *batchv1.Job, p *place) {
	slot := strconv.FormatInt(p.slot(), 10)
	for _, m := range []*metav1.ObjectMeta{&job.ObjectMeta, &job.Spec.Template.ObjectMeta} {
		if m.Labels == nil {
			m.Labels = map[string]string{}
		}
		m.Labels[labelSlot] = slot
	}
	same := encoderLabels()
	same[labelSlot] = slot
	job.Spec.Template.Spec.Affinity = &corev1.Affinity{
		NodeAffinity: &corev1.NodeAffinity{
			RequiredDuringSchedulingIgnoredDuringExecution: o.nodesWithSlot(slot, p.slot() < o.perNode()),
			PreferredDuringSchedulingIgnoredDuringExecution: []corev1.PreferredSchedulingTerm{{
				Weight: 100, Preference: corev1.NodeSelectorTerm{MatchFields: nodeNamed(p.node.Name)},
			}},
		},
		// The hard guarantee that a slot is never used twice. If the limit of a node becomes
		// lower, only the queue counts those in higher slots.
		PodAntiAffinity: &corev1.PodAntiAffinity{
			RequiredDuringSchedulingIgnoredDuringExecution: []corev1.PodAffinityTerm{{
				LabelSelector: &metav1.LabelSelector{MatchLabels: same},
				TopologyKey:   corev1.LabelHostname,
			}},
		},
	}
}

func nodeNamed(name string) []corev1.NodeSelectorRequirement {
	return []corev1.NodeSelectorRequirement{{Key: metav1.ObjectNameField, Operator: corev1.NodeSelectorOpIn, Values: []string{name}}}
}

// nodesWithSlot tells the scheduler the same as converting and maxConversions.
func (o *Options) nodesWithSlot(slot string, unlabelled bool) *corev1.NodeSelector {
	limits := []corev1.NodeSelectorRequirement{{Key: labelMaxConversions, Operator: corev1.NodeSelectorOpGt, Values: []string{slot}}}
	if unlabelled {
		limits = append(limits, corev1.NodeSelectorRequirement{Key: labelMaxConversions, Operator: corev1.NodeSelectorOpDoesNotExist})
	}
	out := &corev1.NodeSelector{} // one of the terms must match
	for _, limit := range limits {
		term := corev1.NodeSelectorTerm{MatchExpressions: []corev1.NodeSelectorRequirement{limit}}
		if len(o.Nodes) == 0 {
			out.NodeSelectorTerms = append(out.NodeSelectorTerms, term)
		}
		for _, name := range o.Nodes {
			term.MatchFields = nodeNamed(name)
			out.NodeSelectorTerms = append(out.NodeSelectorTerms, term)
		}
	}
	return out
}
