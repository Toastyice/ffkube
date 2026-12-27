package controller

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/Toastyice/ffkube/api/v1alpha1"
)

func worker(name, memory, limit string) corev1.Node {
	n := corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: name}, Status: corev1.NodeStatus{
		Allocatable: amounts("64", memory, "9Ti"), Conditions: []corev1.NodeCondition{{Type: corev1.NodeReady, Status: "True"}}}}
	if limit != "" {
		n.Labels = map[string]string{labelMaxConversions: limit}
	}
	return n
}

// slotLabels has no slot for a Job of version 0.2.0.
func slotLabels(slot string) map[string]string {
	if slot == "" {
		return encoderLabels()
	}
	return map[string]string{labelRole: roleEncoder, labelSlot: slot}
}

func memorySpec(memory string) corev1.PodSpec {
	return corev1.PodSpec{Containers: []corev1.Container{{Resources: corev1.ResourceRequirements{Requests: amounts("1", memory, "1Gi")}}}}
}

func runningOn(node, slot, memory string) corev1.Pod {
	p := corev1.Pod{ObjectMeta: metav1.ObjectMeta{Labels: slotLabels(slot)}, Spec: memorySpec(memory), Status: corev1.PodStatus{Phase: corev1.PodRunning}}
	p.Spec.NodeName = node
	return p
}

func waitingJob(slot, memory string) batchv1.Job {
	return batchv1.Job{ObjectMeta: metav1.ObjectMeta{Name: "waiting", UID: types.UID("waiting")},
		Spec: batchv1.JobSpec{Template: corev1.PodTemplateSpec{ObjectMeta: metav1.ObjectMeta{Labels: slotLabels(slot)}, Spec: memorySpec(memory)}}}
}

// Starts files of the given sizes, one after the other, and shows where each one goes.
func TestPlaces(t *testing.T) {
	big, small := worker("big", "32Gi", "3"), worker("small", "8Gi", "")
	for _, tc := range []struct {
		name  string
		o     Options
		nodes []corev1.Node
		jobs  []batchv1.Job
		pods  []corev1.Pod
		files string // memory of each
		want  string
	}{
		{"one per node by default", Options{}, []corev1.Node{worker("a", "32Gi", ""), worker("b", "32Gi", "")}, nil, nil, "1Gi 1Gi 1Gi", "a/0 b/0 -"},
		{"the default for all nodes", Options{PerNode: 2}, []corev1.Node{worker("a", "32Gi", ""), worker("b", "32Gi", "")}, nil, nil, "1Gi 1Gi 1Gi 1Gi 1Gi", "a/0 b/0 a/1 b/1 -"},
		{"the label of a node wins", Options{}, []corev1.Node{big, small}, nil, nil, "1Gi 1Gi 1Gi 1Gi 1Gi", "small/0 big/0 big/1 big/2 -"},
		{"a lower label also wins", Options{PerNode: 5}, []corev1.Node{worker("a", "32Gi", "1")}, nil, nil, "1Gi 1Gi", "a/0 -"},
		{"a label that is no number", Options{}, []corev1.Node{worker("a", "32Gi", "many")}, nil, nil, "1Gi", "-"},
		{"a slot in the middle is used again", Options{}, []corev1.Node{big}, nil,
			[]corev1.Pod{runningOn("big", "0", "1Gi"), runningOn("big", "2", "1Gi")}, "1Gi 1Gi", "big/1 -"},
		{"memory that is already taken", Options{}, []corev1.Node{big}, nil,
			[]corev1.Pod{runningOn("big", "0", "20Gi")}, "12Gi 1Gi", "big/1 -"},
		{"a Job without a node takes a place", Options{}, []corev1.Node{big}, []batchv1.Job{waitingJob("0", "20Gi")}, nil, "12Gi 1Gi", "big/1 -"},
		{"one from version 0.2.0 shares with nobody", Options{PerNode: 3}, []corev1.Node{big, small}, nil,
			[]corev1.Pod{runningOn("big", "", "1Gi")}, "1Gi 1Gi 1Gi 1Gi", "small/0 small/1 small/2 -"},
		{"a limit that became lower", Options{}, []corev1.Node{worker("a", "32Gi", "1")}, nil,
			[]corev1.Pod{runningOn("a", "1", "1Gi")}, "1Gi", "-"},
		{"a large file keeps small ones from its node", Options{}, []corev1.Node{big, small}, nil,
			[]corev1.Pod{runningOn("big", "0", "4Gi")}, "30Gi 1Gi 1Gi", "- small/0 -"},
		{"two large files hold only one node", Options{PerNode: 2}, []corev1.Node{worker("a", "32Gi", ""), worker("b", "32Gi", "")}, nil,
			[]corev1.Pod{runningOn("a", "0", "4Gi"), runningOn("b", "0", "4Gi")}, "30Gi 30Gi 1Gi 1Gi", "- - b/1 -"},
		{"a file that is too large for every node holds none", Options{}, []corev1.Node{big}, nil,
			[]corev1.Pod{runningOn("big", "0", "4Gi")}, "99Gi 1Gi", "- big/1"},
	} {
		all, stuck := tc.o.places(tc.nodes, tc.jobs, tc.pods)
		if len(stuck) > 0 {
			t.Errorf("%s: %d stuck", tc.name, len(stuck))
		}
		var got []string
		for memory := range strings.FieldsSeq(tc.files) {
			needs := amounts("1", memory, "1Gi")
			p := placeFor(all, needs)
			if p == nil {
				got = append(got, "-")
				continue
			}
			got = append(got, fmt.Sprintf("%s/%d", p.node.Name, p.slot()))
			p.take(p.slot(), needs)
		}
		if got := strings.Join(got, " "); got != tc.want {
			t.Errorf("%s: got %q, want %q", tc.name, got, tc.want)
		}
	}
}

func podOfWaiting(node string, phase corev1.PodPhase) corev1.Pod {
	p := runningOn(node, "2", "1Gi")
	p.OwnerReferences, p.Status.Phase = []metav1.OwnerReference{{UID: "waiting"}}, phase
	return p
}

func TestStuck(t *testing.T) {
	big, small := worker("big", "32Gi", "3"), worker("small", "8Gi", "")
	drained := big
	drained.Spec.Unschedulable = true
	// As the queue creates it, for a node with the given number of slots in use.
	job := func(o Options, slot int64, memory string) batchv1.Job {
		j := waitingJob("", memory)
		p := &place{node: &big, slots: map[int64]bool{}}
		for i := range slot {
			p.slots[i] = true
		}
		o.assign(&j, p)
		return j
	}
	removed := job(Options{}, 2, "1Gi")
	removed.DeletionTimestamp = new(metav1.Now())
	waits := podOfWaiting("", corev1.PodPending)
	for _, tc := range []struct {
		name  string
		o     Options
		nodes []corev1.Node
		job   batchv1.Job
		pods  []corev1.Pod
		want  bool
	}{
		{"its slot is free", Options{}, []corev1.Node{big, small}, job(Options{}, 2, "1Gi"), []corev1.Pod{waits}, false},
		{"the large node is drained", Options{}, []corev1.Node{drained, small}, job(Options{}, 2, "1Gi"), []corev1.Pod{waits}, true},
		{"its pod has just succeeded", Options{}, []corev1.Node{drained, small}, job(Options{}, 2, "1Gi"), []corev1.Pod{podOfWaiting("big", corev1.PodSucceeded)}, false},
		{"its pod has just failed", Options{}, []corev1.Node{drained, small}, job(Options{}, 2, "1Gi"), []corev1.Pod{podOfWaiting("big", corev1.PodFailed)}, false},
		{"no other place either", Options{}, []corev1.Node{drained, small}, job(Options{}, 2, "1Gi"), []corev1.Pod{waits, runningOn("small", "0", "1Gi")}, false},
		{"the other place is too small", Options{}, []corev1.Node{drained, small}, job(Options{}, 2, "9Gi"), []corev1.Pod{waits}, false},
		{"its slot waits only for memory", Options{}, []corev1.Node{big, small}, job(Options{}, 2, "30Gi"), []corev1.Pod{waits, runningOn("big", "0", "4Gi")}, false},
		{"already being removed", Options{}, []corev1.Node{drained, small}, removed, []corev1.Pod{waits}, false},
		{"a lower --per-node", Options{}, []corev1.Node{small}, job(Options{PerNode: 2}, 1, "1Gi"), []corev1.Pod{waits, runningOn("small", "0", "1Gi")}, true},
		{"a higher --per-node instead of the label", Options{PerNode: 3}, []corev1.Node{small}, job(Options{}, 2, "1Gi"), []corev1.Pod{waits}, true},
		{"from version 0.2.0", Options{PerNode: 3}, []corev1.Node{small}, waitingJob("", "1Gi"), []corev1.Pod{waits}, false},
	} {
		if _, stuck := tc.o.places(tc.nodes, []batchv1.Job{tc.job}, tc.pods); (len(stuck) > 0) != tc.want {
			t.Errorf("%s: %d stuck, want %t", tc.name, len(stuck), tc.want)
		}
	}

	// Small files must not take the room that a large Job waits for.
	pods := []corev1.Pod{waits, runningOn("big", "0", "4Gi")}
	all, _ := (&Options{}).places([]corev1.Node{big, small}, []batchv1.Job{job(Options{}, 1, "30Gi")}, pods)
	if p := placeFor(all, amounts("1", "1Gi", "1Gi")); p == nil || p.node.Name != "small" {
		t.Errorf("a small file starts on %+v, want small", p)
	}
	if p := placeFor(append(all[:0:0], all[0]), amounts("1", "1Gi", "1Gi")); p != nil {
		t.Error("a small file took the room of a large Job")
	}
	// A node that says nothing about its size must not stop the operator.
	bare := worker("bare", "1Gi", "")
	bare.Status.Allocatable = nil
	(&Options{}).places([]corev1.Node{bare}, nil, []corev1.Pod{runningOn("bare", "0", "1Gi")})
}

// Asks the real scheduler, which must count the same way as the queue.
func TestSeveralPerNode(t *testing.T) {
	t.Parallel()
	c := startCluster(t, "slots")
	label := func(node, limit string) {
		var n corev1.Node
		c.must(c.Get(c.ctx, client.ObjectKey{Name: node}, &n))
		before := n.DeepCopy()
		n.Labels[labelMaxConversions] = limit
		c.must(c.Patch(c.ctx, &n, client.MergeFrom(before)))
	}
	where := func() string {
		var out []string
		for _, p := range c.pods() {
			// Without a kubelet, a pod with a node stays pending.
			if p.Spec.NodeName != "" && p.DeletionTimestamp.IsZero() && p.Status.Phase != corev1.PodSucceeded && p.Status.Phase != corev1.PodFailed {
				out = append(out, strings.TrimPrefix(p.Spec.NodeName, "slots-")+"/"+p.Labels[labelSlot])
			}
		}
		slices.Sort(out)
		return strings.Join(out, " ")
	}
	label(c.worker(1), "3")
	label(c.worker(2), "0")
	for i := 1; i <= 5; i++ {
		c.file(fmt.Sprintf("anime/in/ep%d.mkv", i), time.Duration(100-i)*time.Hour)
	}
	c.library("anime", 0)

	t.Log("three on the node with the label 3, none with 0, one without a label")
	c.wantPhases("ep1.mkv=Running ep2.mkv=Running ep3.mkv=Running ep4.mkv=Running ep5.mkv=Pending")
	if got, want := where(), "worker1/0 worker1/1 worker1/2 worker3/0"; got != want {
		t.Fatalf("got %s, want %s", got, want)
	}

	t.Log("the scheduler refuses a slot twice, even without the queue")
	var job batchv1.Job
	c.must(c.Get(c.ctx, client.ObjectKey{Namespace: c.ns, Name: c.bySource()["ep1.mkv"].Name}, &job))
	extra := &batchv1.Job{ObjectMeta: metav1.ObjectMeta{Name: "rogue", Namespace: c.ns}, Spec: job.Spec}
	extra.Spec.Selector, extra.Spec.Template.Labels = nil, slotLabels(job.Labels[labelSlot])
	c.create(extra)
	c.eventually("the rogue pod is unschedulable", func() (bool, string) {
		for _, p := range c.pods() {
			if p.Labels[batchv1.JobNameLabel] != "rogue" {
				continue
			}
			for _, cond := range p.Status.Conditions {
				if cond.Type == corev1.PodScheduled && cond.Reason == corev1.PodReasonUnschedulable {
					return true, ""
				}
			}
			return false, fmt.Sprintf("on node %q: %v", p.Spec.NodeName, p.Status.Conditions)
		}
		return false, "no pod"
	})
	c.must(c.Delete(c.ctx, extra, client.PropagationPolicy(metav1.DeletePropagationBackground)))
	c.eventually("rogue is gone", func() (bool, string) {
		c.removeTerminating()
		return !slices.ContainsFunc(c.pods(), func(p corev1.Pod) bool { return p.Labels[batchv1.JobNameLabel] == "rogue" }), ""
	})

	t.Log("the next file gets the slot that became free")
	var last string // the one with the highest slot
	for source := range c.bySource() {
		if source != "ep5.mkv" && c.pod(source).Labels[labelSlot] == "2" {
			last = source
		}
	}
	c.end(c.pod(last), 0, success)
	c.eventually("ep5 runs in slot 2", func() (bool, string) { return where() == "worker1/0 worker1/1 worker1/2 worker3/0", where() })

	t.Log("a drained large node: its file moves to a node that has no such slot")
	label(c.worker(2), "1")
	c.eventually("worker2 is open", func() (bool, string) {
		var n corev1.Node
		c.must(c.Get(c.ctx, client.ObjectKey{Name: c.worker(2)}, &n))
		return n.Labels[labelMaxConversions] == "1", ""
	})
	var n corev1.Node
	c.must(c.Get(c.ctx, client.ObjectKey{Name: c.worker(1)}, &n))
	n.Spec.Unschedulable = true
	c.must(c.Update(c.ctx, &n))
	c.end(c.pod("ep5.mkv"), 1, success, corev1.PodCondition{Type: corev1.DisruptionTarget, Status: corev1.ConditionTrue, Reason: "EvictionByEvictionAPI"})
	c.eventually("ep5 runs on worker2", func() (bool, string) {
		c.removeTerminating()
		return strings.Contains(where(), "worker2/0") && c.bySource()["ep5.mkv"].Status.Node == c.worker(2), where() + " " + c.phases()
	})

	t.Log("a conversion that ends on the drained node keeps its Job and its result, although its slot is free nowhere")
	at := func(place string) string {
		for source := range c.bySource() {
			if source == last {
				continue
			}
			if p := c.pod(source); strings.TrimPrefix(p.Spec.NodeName, "slots-")+"/"+p.Labels[labelSlot] == place {
				return source
			}
		}
		t.Fatalf("nothing runs on %s: %s", place, where())
		return ""
	}
	ending := at("worker1/1")
	c.end(c.pod(at("worker3/0")), 0, success)
	c.eventually("worker3 is free", func() (bool, string) { return !strings.Contains(where(), "worker3"), where() })
	c.end(c.pod(ending), 0, success)
	c.eventually(ending+" has a result", func() (bool, string) {
		s := c.bySource()[ending].Status
		return s.Phase == v1alpha1.PhaseSucceeded && s.Output == "x.mkv", fmt.Sprintf("%+v", s)
	})
	if err := c.Get(c.ctx, client.ObjectKey{Namespace: c.ns, Name: c.bySource()[ending].Name}, &job); err != nil || !job.DeletionTimestamp.IsZero() {
		t.Errorf("the Job was removed: %v", err)
	}
}
