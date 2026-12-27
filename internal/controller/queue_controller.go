package controller

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"
	"time"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	"github.com/Toastyice/ffkube/api/v1alpha1"
	"github.com/Toastyice/ffkube/internal/profile"
)

// QueueReconciler starts as many Jobs as there are free nodes. All events
// lead to the same single request, so there is never more than one decision
// at a time.
type QueueReconciler struct {
	client.Client
	// Live reads the API server directly. A stale cache could count a Job
	// that was just created as missing. The Transcodes come from the cache,
	// because there can be thousands; start looks once more at the one it takes.
	Live    client.Reader
	Options *Options
	Refused *refusals // shared with the TranscodeReconciler
}

func (r *QueueReconciler) Reconcile(ctx context.Context, _ ctrl.Request) (ctrl.Result, error) {
	ns := client.InNamespace(r.Options.Namespace)
	var transcodes v1alpha1.TranscodeList
	// Without a copy, so nothing here may change them.
	if err := r.List(ctx, &transcodes, ns, client.UnsafeDisableDeepCopy); err != nil {
		return ctrl.Result{}, err
	}
	queueSize.observe(transcodes.Items)
	var jobs batchv1.JobList
	if err := r.Live.List(ctx, &jobs, ns, client.MatchingLabels(encoderLabels())); err != nil {
		return ctrl.Result{}, err
	}
	var pods corev1.PodList
	if err := r.Live.List(ctx, &pods, ns, client.MatchingLabels(encoderLabels())); err != nil {
		return ctrl.Result{}, err
	}
	var nodes corev1.NodeList
	if err := r.List(ctx, &nodes); err != nil {
		return ctrl.Result{}, err
	}
	converting := r.Options.converting(nodes.Items)
	var libs v1alpha1.MediaLibraryList
	if err := r.List(ctx, &libs, ns); err != nil {
		return ctrl.Result{}, err
	}

	var single v1alpha1.FFmpegJobList
	if err := r.List(ctx, &single, ns, client.UnsafeDisableDeepCopy); err != nil {
		return ctrl.Result{}, err
	}
	observeFFmpegJobs(single.Items)

	profiles, err := r.profiles(ctx)
	if err != nil {
		return ctrl.Result{}, err
	}

	free := freeNodes(converting, jobs.Items, pods.Items)
	libraries := make(map[string]*v1alpha1.MediaLibrary, len(libs.Items))
	for i := range libs.Items {
		libraries[libs.Items[i].Name] = &libs.Items[i]
	}
	running := conversionsByLibrary(jobs.Items)
	started := map[string]bool{} // by result
	refused := map[string]bool{} // by library
	now := time.Now()
	waiting := candidates(transcodes.Items, jobs.Items, libraries)
	first := readyFFmpegJobs(single.Items, jobs.Items)
	uids := make([]types.UID, 0, len(first)+len(waiting))
	for _, j := range first {
		uids = append(uids, j.UID)
	}
	for _, t := range waiting {
		uids = append(uids, t.UID)
	}
	r.Refused.keep(uids)

	free, stopped, err := r.startFFmpegJobs(ctx, first, profiles, free, now)
	if err != nil {
		return ctrl.Result{}, err
	}
	if stopped {
		refused[""] = true // no library has this name
	}
	for _, t := range waiting {
		if len(free) == 0 {
			break
		}
		// The status of the library or the Transcode explains each of these.
		lib := libraries[t.Spec.Library]
		prof := profiles[lib.Spec.ProfileRef.Name]
		if _, _, err := r.Options.share(lib.Spec.Claim); err != nil {
			continue
		}
		if prof == nil || checkPaths(&lib.Spec) != nil || checkOverlap(lib, libs.Items) != nil || heldBack(t, lib) != "" || started[resultOf(t, lib)] {
			continue
		}
		if ok, err := mayStart(&lib.Spec, now); err != nil || !ok {
			continue
		}
		if atLimit(&lib.Spec, running[lib.Name]) {
			continue
		}
		// A quota refuses every file. One try per library and pass is enough to
		// reach the next file, without a request for each of thousands.
		if refused[t.Spec.Library] || r.Refused.paused(t.UID, now) {
			continue
		}
		// A file that needs a larger node than those that are free does not
		// hold up the others. One that fits nowhere never starts.
		node := smallest(free, r.Options.defaultsFor(&prof.Spec.Video).resourcesFor(&prof.Spec.Resources, t.Spec.SourceBytes).Requests)
		if node == nil {
			continue
		}
		if ok, err := r.start(ctx, t, lib, prof); errors.Is(err, errRefused) {
			log.FromContext(ctx).Info("job refused", "file", t.Spec.Source, "transcode", t.Name, "reason", err.Error())
			r.Refused.add(t.UID, err, now)
			refused[t.Spec.Library] = true
			continue
		} else if err != nil {
			return ctrl.Result{}, fmt.Errorf("start %s: %w", t.Name, err)
		} else if !ok {
			continue
		}
		started[resultOf(t, lib)] = true
		running[lib.Name]++
		// The scheduler may choose another node, but it is one of the free ones.
		free = without(free, node)
	}
	if hasOrphan(jobs.Items, pods.Items) {
		return ctrl.Result{RequeueAfter: orphanInterval}, nil
	}
	if len(refused) > 0 {
		return ctrl.Result{RequeueAfter: refusedInterval}, nil
	}
	return ctrl.Result{RequeueAfter: time.Minute}, nil
}

// profiles returns all valid profiles by name.
func (r *QueueReconciler) profiles(ctx context.Context) (map[string]*v1alpha1.TranscodeProfile, error) {
	var l v1alpha1.TranscodeProfileList
	if err := r.List(ctx, &l, client.InNamespace(r.Options.Namespace)); err != nil {
		return nil, err
	}
	out := make(map[string]*v1alpha1.TranscodeProfile, len(l.Items))
	for i := range l.Items {
		if profile.Prepare(&l.Items[i].Spec) == nil {
			out[l.Items[i].Name] = &l.Items[i]
		}
	}
	return out, nil
}

const orphanInterval = 5 * time.Second

// hasOrphan finds a pod that holds a node although its Job is gone. That
// happens if a file is removed just when its Job is created. Nothing wakes the
// queue when such a pod ends, because only Jobs are watched.
func hasOrphan(jobs []batchv1.Job, pods []corev1.Pod) bool {
	exists := make(map[types.UID]bool, len(jobs))
	for _, j := range jobs {
		exists[j.UID] = true
	}
	return slices.ContainsFunc(pods, func(p corev1.Pod) bool {
		owner := metav1.GetControllerOf(&p)
		return p.Status.Phase != corev1.PodSucceeded && p.Status.Phase != corev1.PodFailed && (owner == nil || !exists[owner.UID])
	})
}

// start returns false if the entry has changed since the cache heard of it. That
// change arrives as an event and wakes the queue again.
func (r *QueueReconciler) start(ctx context.Context, cached *v1alpha1.Transcode, lib *v1alpha1.MediaLibrary, prof *v1alpha1.TranscodeProfile) (bool, error) {
	t := &v1alpha1.Transcode{}
	if err := r.Live.Get(ctx, client.ObjectKeyFromObject(cached), t); err != nil {
		return false, client.IgnoreNotFound(err)
	}
	if t.UID != cached.UID || !t.DeletionTimestamp.IsZero() || t.Spec.Suspend || t.Status.Phase != v1alpha1.PhasePending {
		return false, nil
	}
	job, err := newJob(r.Options, t, lib, prof)
	if err != nil {
		return false, err
	}
	if err := r.create(ctx, t, job); err != nil {
		return false, err
	}
	log.FromContext(ctx).Info("started", "file", t.Spec.Source, "transcode", t.Name)
	return true, nil
}

// startFFmpegJobs goes first, because someone usually waits for these. The status of each
// explains why it does not start. It returns the nodes that are left, and whether
// Kubernetes refused a Job.
func (r *QueueReconciler) startFFmpegJobs(ctx context.Context, ready []*v1alpha1.FFmpegJob, profiles map[string]*v1alpha1.TranscodeProfile,
	free []*corev1.Node, now time.Time) (left []*corev1.Node, refused bool, err error) {
	for _, j := range ready {
		var prof *v1alpha1.TranscodeProfile
		if ref := j.Spec.ProfileRef; ref != nil {
			prof = profiles[ref.Name]
		}
		cannot := prof == nil && (j.Spec.ProfileRef != nil || !r.Options.AllowArgs)
		if _, _, err := r.Options.share(j.Spec.Claim); err != nil || cannot || r.Refused.paused(j.UID, now) {
			continue
		}
		node := smallest(free, r.Options.needs(j, prof, j.Status.SourceBytes).Requests)
		if node == nil {
			continue
		}
		if ok, err := r.startFFmpegJob(ctx, j, prof); errors.Is(err, errRefused) {
			log.FromContext(ctx).Info("job refused", "file", mainInput(&j.Spec), "ffmpegjob", j.Name, "reason", err.Error())
			r.Refused.add(j.UID, err, now)
			return free, true, nil // the next one follows soon, see refusedInterval
		} else if err != nil {
			return free, false, fmt.Errorf("start %s: %w", j.Name, err)
		} else if ok {
			free = without(free, node)
		}
	}
	return free, false, nil
}

// startFFmpegJob does the same as start for an FFmpegJob.
func (r *QueueReconciler) startFFmpegJob(ctx context.Context, cached *v1alpha1.FFmpegJob, prof *v1alpha1.TranscodeProfile) (bool, error) {
	j := &v1alpha1.FFmpegJob{}
	if err := r.Live.Get(ctx, client.ObjectKeyFromObject(cached), j); err != nil {
		return false, client.IgnoreNotFound(err)
	}
	if j.UID != cached.UID || !mayStartFFmpegJob(j) {
		return false, nil
	}
	job, err := newFFmpegJob(r.Options, j, prof)
	if err != nil {
		return false, err
	}
	if err := r.create(ctx, j, job); err != nil {
		return false, err
	}
	log.FromContext(ctx).Info("started", "file", mainInput(&j.Spec), "ffmpegjob", j.Name)
	return true, nil
}

func (r *QueueReconciler) create(ctx context.Context, owner client.Object, job *batchv1.Job) error {
	if err := controllerutil.SetControllerReference(owner, job, r.Scheme()); err != nil {
		return err
	}
	if err := r.Create(ctx, job); isRefusal(err) {
		return fmt.Errorf("%w: %w", errRefused, err)
	} else if err != nil && !apierrors.IsAlreadyExists(err) {
		return err
	}
	return nil
}

// freeNodes returns the usable nodes without a conversion, minus one for each
// Job that has not been given a node yet.
func freeNodes(nodes []corev1.Node, jobs []batchv1.Job, pods []corev1.Pod) []*corev1.Node {
	busy := map[string]bool{}
	placed := map[types.UID]bool{}
	for _, p := range pods {
		if p.Spec.NodeName == "" || p.Status.Phase == corev1.PodSucceeded || p.Status.Phase == corev1.PodFailed {
			continue
		}
		busy[p.Spec.NodeName] = true
		for _, o := range p.OwnerReferences {
			placed[o.UID] = true
		}
	}
	var free []*corev1.Node
	for i := range nodes {
		if nodeUsable(&nodes[i]) && !busy[nodes[i].Name] {
			free = append(free, &nodes[i])
		}
	}
	for i := range jobs {
		if jobFinished(&jobs[i]) != nil || placed[jobs[i].UID] {
			continue
		}
		var needs corev1.ResourceList
		if c := jobs[i].Spec.Template.Spec.Containers; len(c) > 0 {
			needs = c[0].Resources.Requests
		}
		if n := smallest(free, needs); n != nil {
			free = without(free, n)
		} // else it waits for a busy node and cannot take one of these
	}
	return free
}

// smallest returns the smallest node that is large enough, or nil. Larger ones
// stay free for files that need them.
func smallest(nodes []*corev1.Node, needs corev1.ResourceList) *corev1.Node {
	var best *corev1.Node
	for _, n := range nodes {
		if !fits(n, needs) {
			continue
		}
		if best == nil || cmp.Or(n.Status.Allocatable.Memory().Cmp(*best.Status.Allocatable.Memory()),
			n.Status.Allocatable.Cpu().Cmp(*best.Status.Allocatable.Cpu())) < 0 {
			best = n
		}
	}
	return best
}

// conversionsByLibrary counts the Jobs that are not finished, also those without a pod.
func conversionsByLibrary(jobs []batchv1.Job) map[string]int32 {
	out := map[string]int32{}
	for i := range jobs {
		if jobFinished(&jobs[i]) == nil && !isReport(&jobs[i]) {
			out[jobs[i].Labels[labelLibrary]]++ // FFmpegJobs have no library
		}
	}
	return out
}

// atLimit reports whether a library must wait until one of its conversions ends. A report
// never must, because it is quick and somebody waits for it.
func atLimit(spec *v1alpha1.MediaLibrarySpec, running int32) bool {
	return spec.MaxConversions > 0 && running >= spec.MaxConversions && spec.Mode != v1alpha1.ModeReport
}

func without(nodes []*corev1.Node, n *corev1.Node) []*corev1.Node {
	return slices.DeleteFunc(nodes, func(o *corev1.Node) bool { return o == n })
}

// candidates returns what may start, best first.
func candidates(all []v1alpha1.Transcode, jobs []batchv1.Job, libs map[string]*v1alpha1.MediaLibrary) []*v1alpha1.Transcode {
	hasJob := make(map[string]bool, len(jobs))
	for _, j := range jobs {
		hasJob[j.Name] = true
	}
	source := func(t *v1alpha1.Transcode) string { return t.Spec.Library + "/" + t.Spec.Source }
	busy, results := map[string]bool{}, map[string]bool{}
	for i := range all {
		if hasJob[all[i].Name] && !all[i].Status.Phase.Finished() {
			busy[source(&all[i])] = true
			results[resultOf(&all[i], libs[all[i].Spec.Library])] = true
		}
	}
	var out []*v1alpha1.Transcode
	for i := range all {
		t := &all[i]
		lib := libs[t.Spec.Library]
		if t.Status.Phase != v1alpha1.PhasePending || t.Spec.Suspend || !t.DeletionTimestamp.IsZero() || hasJob[t.Name] ||
			lib == nil || lib.Spec.Suspend || !lib.DeletionTimestamp.IsZero() || busy[source(t)] || results[resultOf(t, lib)] {
			continue
		}
		out = append(out, t)
	}
	// If two versions of one file wait, only the newer entry is still true.
	newest := map[string]*v1alpha1.Transcode{}
	for _, t := range out {
		if n := newest[source(t)]; n == nil || t.CreationTimestamp.After(n.CreationTimestamp.Time) {
			newest[source(t)] = t
		}
	}
	out = slices.DeleteFunc(out, func(t *v1alpha1.Transcode) bool { return newest[source(t)] != t })
	slices.SortStableFunc(out, func(a, b *v1alpha1.Transcode) int {
		return cmp.Or(
			cmp.Compare(libs[b.Spec.Library].Spec.Priority, libs[a.Spec.Library].Spec.Priority),
			a.Spec.SourceModTime.Compare(b.Spec.SourceModTime.Time),
			cmp.Compare(a.Spec.Source, b.Spec.Source),
		)
	})
	return out
}

func (r *QueueReconciler) SetupWithManager(mgr ctrl.Manager) error {
	one := handler.EnqueueRequestsFromMapFunc(func(context.Context, client.Object) []reconcile.Request {
		return []reconcile.Request{{NamespacedName: types.NamespacedName{Name: "queue"}}}
	})
	return ctrl.NewControllerManagedBy(mgr).
		Named("queue").
		Watches(&v1alpha1.Transcode{}, one).
		Watches(&v1alpha1.FFmpegJob{}, one).
		Watches(&v1alpha1.MediaLibrary{}, one).
		Watches(&v1alpha1.TranscodeProfile{}, one).
		Watches(&batchv1.Job{}, one).
		Watches(&corev1.Node{}, one).
		Complete(r)
}

// resultOf is where a file will be published, without the extension, which only the
// converter knows. Two files with the same one, such as ep.avi and ep.mp4, must not
// run side by side: the second would be encoded for nothing.
func resultOf(t *v1alpha1.Transcode, lib *v1alpha1.MediaLibrary) string {
	if lib == nil {
		return ""
	}
	return lib.Spec.Claim + ":" + path.Join(lib.Spec.OutputPath, strings.TrimSuffix(t.Spec.Source, path.Ext(t.Spec.Source)))
}
