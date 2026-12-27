// Package controller contains the operator's control loops.
//
//   - LibraryReconciler scans folders and creates Transcodes.
//   - QueueReconciler decides what may start and creates Jobs.
//   - TranscodeReconciler follows Jobs and is the only writer of Transcode
//     status.
//   - FFmpegJobReconciler does the same for FFmpegJobs, which users create.
package controller

import (
	"fmt"
	"net/http"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/Toastyice/ffkube/api/v1alpha1"
)

type Options struct {
	Namespace string
	// MediaRoot is where the operator itself sees the media share.
	MediaRoot string
	// MediaClaim is the PersistentVolumeClaim of the same share, for Jobs.
	MediaClaim string
	// MoreClaims are further shares that a library can name. The operator sees each in
	// a folder of ClaimsRoot with the name of the claim.
	MoreClaims []string
	ClaimsRoot string
	Image      string
	// PullSecrets are needed if the registry is private.
	PullSecrets []corev1.LocalObjectReference
	// Nodes are the names of the nodes that convert. If empty, all nodes
	// convert that accept normal pods. Taints usually exclude control planes.
	Nodes []string

	CPURequest    resource.Quantity
	MemoryRequest resource.Quantity
	MemoryLimit   resource.Quantity
	PriorityClass string
	RunAsUser     int64
	RunAsGroup    int64

	// AllowArgs lets FFmpegJobs run ffmpeg with any arguments.
	AllowArgs bool

	Retries     int32
	JobDeadline time.Duration
	// KeepSucceeded is how long finished Transcodes stay visible.
	KeepSucceeded time.Duration
	// PollInterval is how often progress is read.
	PollInterval time.Duration
	// HTTP reads progress from pods.
	HTTP *http.Client
}

const (
	labelLibrary = v1alpha1.Group + "/library"
	labelRole    = v1alpha1.Group + "/role"
	roleEncoder  = "encoder"
	labelMode    = v1alpha1.Group + "/mode" // of the library when the Job was created
	labelArgs    = v1alpha1.Group + "/args" // the pod runs arguments of a user; for the NetworkPolicy in the chart

	containerName = "convert"
	ffmpegName    = "ffmpeg" // runs before it, only for arguments of a user
	mediaMount    = "/media"
	inputMount    = "/input" // of an FFmpegJob; the same share, read-only
	scratchMount  = "/scratch"
	profileEnv    = "MEDIA_PROFILE"
)

// ConverterImage turns "registry/ffkube/operator:7" into
// "registry/ffkube/converter:7". A digest is dropped, because it belongs to
// the operator image only.
func ConverterImage(operator string) (string, error) {
	image, _, _ := strings.Cut(operator, "@")
	dir, last := path.Split(image)
	name, tag, _ := strings.Cut(last, ":")
	if name != "operator" || tag == "" {
		return "", fmt.Errorf("image %q is not named operator:VERSION", operator)
	}
	return dir + "converter:" + tag, nil
}

// isReport reports whether a Job only looks at its file.
func isReport(j *batchv1.Job) bool { return j.Labels[labelMode] == string(v1alpha1.ModeReport) }

// share returns the claim that a library or an FFmpegJob names, and where the operator itself sees it.
func (o *Options) share(name string) (claim, root string, err error) {
	switch {
	case name == "":
		return o.MediaClaim, o.MediaRoot, nil
	case name == o.MediaClaim:
		// Two spellings of one share would hide that the folders of two libraries overlap.
		return "", "", fmt.Errorf("claim %s is the one of the operator, so leave out claim", name)
	case !slices.Contains(o.MoreClaims, name):
		return "", "", fmt.Errorf("the operator does not have the claim %s; add it to media.moreClaims in the chart, or see --more-claims", name)
	}
	return name, filepath.Join(o.ClaimsRoot, name), nil
}

// heldBack explains why a library in report mode does not start a file, or
// returns "". A report could not judge an interrupted conversion, because its
// original may already be in the trash.
func heldBack(t *v1alpha1.Transcode, lib *v1alpha1.MediaLibrary) string {
	if lib.Spec.Mode == v1alpha1.ModeReport && t.Status.StartTime != nil {
		return "its conversion has already started; it continues when the library's mode is Convert"
	}
	return ""
}

func encoderLabels() map[string]string { return map[string]string{labelRole: roleEncoder} }

// nodeUsable reports whether a new conversion could start on the node.
func nodeUsable(n *corev1.Node) bool {
	if n.Spec.Unschedulable || !n.DeletionTimestamp.IsZero() {
		return false
	}
	for _, t := range n.Spec.Taints {
		if t.Effect == corev1.TaintEffectNoSchedule || t.Effect == corev1.TaintEffectNoExecute {
			return false
		}
	}
	for _, c := range n.Status.Conditions {
		if c.Type == corev1.NodeReady {
			return c.Status == corev1.ConditionTrue
		}
	}
	return false
}

// converting returns the nodes that were chosen for conversions.
func (o *Options) converting(all []corev1.Node) []corev1.Node {
	if len(o.Nodes) == 0 {
		return all
	}
	return slices.DeleteFunc(all, func(n corev1.Node) bool { return !slices.Contains(o.Nodes, n.Name) })
}

// nodeAffinity tells the scheduler the same.
func (o *Options) nodeAffinity() *corev1.NodeAffinity {
	if len(o.Nodes) == 0 {
		return nil
	}
	var terms []corev1.NodeSelectorTerm // one of them must match
	for _, name := range o.Nodes {
		terms = append(terms, corev1.NodeSelectorTerm{MatchFields: []corev1.NodeSelectorRequirement{{
			Key: metav1.ObjectNameField, Operator: corev1.NodeSelectorOpIn, Values: []string{name},
		}}})
	}
	return &corev1.NodeAffinity{RequiredDuringSchedulingIgnoredDuringExecution: &corev1.NodeSelector{NodeSelectorTerms: terms}}
}

// reserved reports whether a taint keeps conversions away for good. Taints
// that Kubernetes itself sets, such as for a cordoned node, are temporary.
func reserved(n *corev1.Node) bool {
	return slices.ContainsFunc(n.Spec.Taints, func(t corev1.Taint) bool {
		return t.Effect != corev1.TaintEffectPreferNoSchedule && !strings.HasPrefix(t.Key, "node.kubernetes.io/")
	})
}

// scratchFor returns the local disk that a node must have free for a conversion, and
// the size of the volume, which is the most it may use. The converter stops a little
// earlier, see convert.ScratchGuard.
//
// The container gets no limit for ephemeral-storage. The volume has one, the rest of
// the container is read-only, and a second limit that also counts the logs could
// remove the pod before the converter stops by itself.
func scratchFor(p *v1alpha1.ResourcesSpec, sourceBytes int64) (request, volume int64) {
	if p.Scratch != nil {
		return p.Scratch.Value(), p.Scratch.Value()
	}
	// The result is normally smaller than the source. The volume leaves room for the
	// rare one that is larger, without letting it fill the node.
	return sourceBytes + gib, 2*sourceBytes + gib
}

// resourcesFor combines the profile with the operator's own settings. The
// profile wins: if it sets only a request or only a limit, and the other one from
// the operator contradicts it, that one follows. The request also has the local
// disk for the file.
func (o *Options) resourcesFor(p *v1alpha1.ResourcesSpec, sourceBytes int64) corev1.ResourceRequirements {
	disk, _ := scratchFor(p, sourceBytes)
	out := corev1.ResourceRequirements{
		Requests: corev1.ResourceList{
			corev1.ResourceCPU:              o.CPURequest,
			corev1.ResourceMemory:           o.MemoryRequest,
			corev1.ResourceEphemeralStorage: *resource.NewQuantity(disk, resource.BinarySI),
		},
		// No CPU limit, so that idle cores are used.
		Limits: corev1.ResourceList{corev1.ResourceMemory: o.MemoryLimit},
	}
	set := func(name corev1.ResourceName, request, limit *resource.Quantity) {
		if request != nil {
			out.Requests[name] = *request
		}
		if limit != nil {
			out.Limits[name] = *limit
		}
		r, l := out.Requests[name], out.Limits[name]
		if l.IsZero() || r.Cmp(l) <= 0 {
			return
		}
		if limit != nil {
			out.Requests[name] = l
		} else if request != nil {
			out.Limits[name] = r
		}
	}
	set(corev1.ResourceCPU, p.Requests.CPU, p.Limits.CPU)
	set(corev1.ResourceMemory, p.Requests.Memory, p.Limits.Memory)
	return out
}

// fits reports whether a node is large enough. It does not know what other pods
// on the node use; that is the scheduler's job.
func fits(n *corev1.Node, needs corev1.ResourceList) bool {
	for name, need := range needs {
		if has := n.Status.Allocatable[name]; has.Cmp(need) < 0 {
			return false
		}
	}
	return true
}

// noNodeFor explains why no worker could ever run a conversion that needs this
// much, or returns "". Such a file must not take a place that others could use.
func noNodeFor(nodes []corev1.Node, needs corev1.ResourceList) string {
	largest := corev1.ResourceList{}
	found := false
	for i := range nodes {
		if reserved(&nodes[i]) {
			continue
		}
		if fits(&nodes[i], needs) {
			return ""
		}
		found = true
		for name := range needs {
			if has := nodes[i].Status.Allocatable[name]; has.Cmp(largest[name]) > 0 {
				largest[name] = has
			}
		}
	}
	if !found {
		return "no node accepts conversions, check --nodes and taints"
	}
	inGiB := func(q resource.Quantity) string { return fmt.Sprintf("%.2f GiB", float64(q.Value())/gib) }
	for _, kind := range []struct {
		name corev1.ResourceName
		text string
		show func(resource.Quantity) string
	}{
		{corev1.ResourceEphemeralStorage, "local disk", inGiB},
		{corev1.ResourceMemory, "memory", inGiB},
		{corev1.ResourceCPU, "CPU", func(q resource.Quantity) string { return fmt.Sprintf("%.4g cores", q.AsApproximateFloat64()) }},
	} {
		need, most := needs[kind.name], largest[kind.name]
		if need.Cmp(most) > 0 {
			return fmt.Sprintf("needs %s of %s, but the largest worker has %s", kind.show(need), kind.text, kind.show(most))
		}
	}
	return "no single worker has enough CPU, memory and local disk"
}
