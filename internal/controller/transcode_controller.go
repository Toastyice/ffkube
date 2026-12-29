package controller

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"slices"
	"strconv"
	"time"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/tools/events"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/handler"

	"github.com/Toastyice/ffkube/api/v1alpha1"
	"github.com/Toastyice/ffkube/internal/convert"
)

// TranscodeReconciler copies what happens to a Job into the Transcode, and
// handles suspend and retry.
type TranscodeReconciler struct {
	client.Client
	Live    client.Reader // see QueueReconciler
	Events  events.EventRecorder
	Options *Options
	Refused *refusals // filled by the QueueReconciler
}

func (r *TranscodeReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	if result, idle, err := r.idle(ctx, req); err != nil || idle {
		return result, err
	}
	var t v1alpha1.Transcode
	if err := r.Live.Get(ctx, req.NamespacedName, &t); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	if !t.DeletionTimestamp.IsZero() {
		return ctrl.Result{}, r.cleanUp(ctx, &t)
	}
	before := t.DeepCopy()

	if _, retry := t.Annotations[v1alpha1.RetryAnnotation]; retry {
		done, err := r.retry(ctx, &t)
		if err != nil || !done {
			return ctrl.Result{}, err
		}
		before = t.DeepCopy()
	}

	result, err := r.sync(ctx, &t)
	if err != nil {
		return ctrl.Result{}, err
	}
	t.Status.File = shortName(t.Spec.Source)
	if !equality.Semantic.DeepEqual(before.Status, t.Status) {
		if err := r.Status().Patch(ctx, &t, client.MergeFrom(before)); err != nil {
			return ctrl.Result{}, client.IgnoreNotFound(err)
		}
		r.announce(before, &t)
	}
	return result, nil
}

// idle answers from the cache whether there is nothing to do, as for nearly all
// entries of a long queue. A stale answer does no harm: whatever the cache has not
// heard of yet arrives as an event and leads to the next call.
func (r *TranscodeReconciler) idle(ctx context.Context, req ctrl.Request) (ctrl.Result, bool, error) {
	var t v1alpha1.Transcode
	if err := r.Get(ctx, req.NamespacedName, &t); err != nil {
		return ctrl.Result{}, false, client.IgnoreNotFound(err)
	}
	_, retry := t.Annotations[v1alpha1.RetryAnnotation]
	if retry || !t.DeletionTimestamp.IsZero() || t.Status.File != shortName(t.Spec.Source) {
		return ctrl.Result{}, false, nil
	}
	var job batchv1.Job
	err := r.Get(ctx, req.NamespacedName, &job)
	if client.IgnoreNotFound(err) != nil {
		return ctrl.Result{}, false, err
	}
	hasJob := err == nil
	switch {
	case t.Status.Phase.Finished():
		left, expires := r.untilExpiry(&t, hasJob)
		return ctrl.Result{RequeueAfter: left}, !expires || left > 0, nil
	case t.Status.Phase == v1alpha1.PhaseHeld:
		next := t.DeepCopy()
		folder, err := r.folderJob(ctx, &t)
		if err != nil || folder != nil && jobFinished(folder) != nil {
			return ctrl.Result{}, false, err
		}
		err = r.whyHeld(ctx, next, folder)
		return ctrl.Result{RequeueAfter: time.Minute}, err == nil && next.Status.Message == t.Status.Message, err
	case t.Status.Phase == v1alpha1.PhasePending && !t.Spec.Suspend && !hasJob:
		message, err := r.whyWaiting(ctx, &t)
		return ctrl.Result{RequeueAfter: time.Minute}, err == nil && message == t.Status.Message, err
	}
	return ctrl.Result{}, false, nil
}

// cleanUp stops the Job of a deleted Transcode and lets the Transcode go once
// the Job, and with it the pod, is gone.
func (r *TranscodeReconciler) cleanUp(ctx context.Context, t *v1alpha1.Transcode) error {
	if !controllerutil.ContainsFinalizer(t, v1alpha1.JobFinalizer) {
		return nil
	}
	job, err := r.job(ctx, t)
	if err != nil {
		return err
	}
	if job != nil {
		return deleteJob(ctx, r.Client, job) // its removal triggers the next call
	}
	before := t.DeepCopy()
	controllerutil.RemoveFinalizer(t, v1alpha1.JobFinalizer)
	return client.IgnoreNotFound(r.Patch(ctx, t, client.MergeFrom(before)))
}

func (r *TranscodeReconciler) sync(ctx context.Context, t *v1alpha1.Transcode) (ctrl.Result, error) {
	st := &t.Status
	if st.Phase.Finished() {
		return r.expire(ctx, t)
	}
	if st.Phase == v1alpha1.PhaseHeld {
		return r.held(ctx, t)
	}
	job, err := r.job(ctx, t)
	if err != nil {
		return ctrl.Result{}, err
	}
	var end *batchv1.JobCondition
	if job != nil {
		end = jobFinished(job)
	}
	switch {
	case end != nil:
		return ctrl.Result{}, finish(ctx, r.Live, st, job, end)
	case t.Spec.Suspend && job != nil && job.DeletionTimestamp.IsZero():
		// Look once more: the pod may have started since the last time, and
		// the status then stays like this until the pod is gone.
		if err := r.Options.follow(ctx, r.Live, st, job); err != nil {
			return ctrl.Result{}, err
		}
		st.Message = "stopping"
		return ctrl.Result{}, deleteJob(ctx, r.Client, job)
	case t.Spec.Suspend && job == nil:
		*st = v1alpha1.TranscodeStatus{Phase: v1alpha1.PhaseSuspended, StartTime: st.StartTime}
	case job == nil:
		if st.Phase != v1alpha1.PhasePending {
			*st = v1alpha1.TranscodeStatus{Phase: v1alpha1.PhasePending, StartTime: st.StartTime}
		}
		st.Message, err = r.whyWaiting(ctx, t)
		return ctrl.Result{RequeueAfter: time.Minute}, err
	case !job.DeletionTimestamp.IsZero():
		st.Message = "stopping"
	default:
		return ctrl.Result{RequeueAfter: r.Options.PollInterval}, r.Options.follow(ctx, r.Live, st, job)
	}
	return ctrl.Result{}, nil
}

// whyWaiting explains why a file without a Job does not start. It is empty if only
// other files are ahead of it.
func (r *TranscodeReconciler) whyWaiting(ctx context.Context, t *v1alpha1.Transcode) (string, error) {
	var lib v1alpha1.MediaLibrary
	if err := r.Get(ctx, client.ObjectKey{Namespace: t.Namespace, Name: t.Spec.Library}, &lib); client.IgnoreNotFound(err) != nil {
		return "", err
	}
	if held := heldBack(t, &lib); held != "" {
		return held, nil
	}
	if other, err := r.sameResult(ctx, t, &lib); err != nil {
		return "", err
	} else if other != "" {
		return fmt.Sprintf("waits for %s, which has the same name without the extension", other), nil
	}
	// If the profile is missing, the library says so.
	var prof v1alpha1.TranscodeProfile
	if err := r.Get(ctx, client.ObjectKey{Namespace: t.Namespace, Name: lib.Spec.ProfileRef.Name}, &prof); client.IgnoreNotFound(err) != nil {
		return "", err
	}
	var nodes corev1.NodeList
	if err := r.List(ctx, &nodes, client.UnsafeDisableDeepCopy); err != nil {
		return "", err
	}
	needs := r.Options.defaultsFor(&prof.Spec).resourcesFor(&prof.Spec.Resources, t.Spec.SourceBytes).Requests
	if none := noNodeFor(r.Options.converting(nodes.Items), needs); none != "" {
		return none, nil
	}
	return r.Refused.reason(t.UID), nil
}

// sameResult returns a file that is being converted and gets the same name as t.
func (r *TranscodeReconciler) sameResult(ctx context.Context, t *v1alpha1.Transcode, lib *v1alpha1.MediaLibrary) (string, error) {
	var jobs batchv1.JobList
	if err := r.List(ctx, &jobs, client.InNamespace(t.Namespace), client.MatchingLabels(encoderLabels()), client.UnsafeDisableDeepCopy); err != nil {
		return "", err
	}
	for _, j := range jobs.Items {
		var other v1alpha1.Transcode
		var otherLib v1alpha1.MediaLibrary
		if err := r.Get(ctx, client.ObjectKeyFromObject(&j), &other); client.IgnoreNotFound(err) != nil {
			return "", err
		}
		if err := r.Get(ctx, client.ObjectKey{Namespace: t.Namespace, Name: other.Spec.Library}, &otherLib); client.IgnoreNotFound(err) != nil {
			return "", err
		}
		if jobFinished(&j) != nil && other.Status.Phase != v1alpha1.PhaseHeld {
			continue
		}
		if other.Name != "" && other.Name != t.Name && resultOf(&other, &otherLib) == resultOf(t, lib) {
			return other.Spec.Source, nil
		}
	}
	return "", nil
}

func (r *TranscodeReconciler) job(ctx context.Context, t *v1alpha1.Transcode) (*batchv1.Job, error) {
	return ownJob(ctx, r.Live, t, t.Name)
}

var errForeignJob = errors.New("belongs to something else")

// ownJob returns the Job of a Transcode or FFmpegJob, or nil.
func ownJob(ctx context.Context, live client.Reader, owner client.Object, name string) (*batchv1.Job, error) {
	var job batchv1.Job
	if err := live.Get(ctx, client.ObjectKey{Namespace: owner.GetNamespace(), Name: name}, &job); err != nil {
		return nil, client.IgnoreNotFound(err)
	}
	if !metav1.IsControlledBy(&job, owner) {
		return nil, fmt.Errorf("job %s %w", job.Name, errForeignJob)
	}
	return &job, nil
}

// deleteJob keeps the Job visible until its pod is really gone, so that a
// second pod cannot start while the first one is still writing.
func deleteJob(ctx context.Context, c client.Client, job *batchv1.Job) error {
	if !job.DeletionTimestamp.IsZero() {
		return nil
	}
	return client.IgnoreNotFound(c.Delete(ctx, job, client.PropagationPolicy(metav1.DeletePropagationForeground)))
}

// follow updates the status while the Job is active.
func (o *Options) follow(ctx context.Context, live client.Reader, st *v1alpha1.TranscodeStatus, job *batchv1.Job) error {
	pod, err := latestPod(ctx, live, job)
	if err != nil {
		return err
	}
	phase := v1alpha1.PhaseRunning
	if pod == nil || pod.Spec.NodeName == "" {
		phase = v1alpha1.PhasePending
	}
	// Even while pending, the start time says that there is a Job.
	if st.Phase != phase || (st.StartTime == nil && !isReport(job)) {
		*st = v1alpha1.TranscodeStatus{Phase: phase, StartTime: startTime(job)}
	}
	st.Message = ""
	if pod == nil || pod.Status.Phase == corev1.PodFailed {
		st.Node, st.TranscodeProgress = "", v1alpha1.TranscodeProgress{}
		st.Message = "waiting for the next attempt"
		if pod == nil {
			st.Message = "waiting for a pod"
		}
		return nil
	}
	if st.Node != pod.Spec.NodeName {
		st.Node, st.TranscodeProgress = pod.Spec.NodeName, v1alpha1.TranscodeProgress{}
	}
	if pod.Status.Phase == corev1.PodPending && !ffmpegRuns(pod) {
		st.Message = waitingFor(pod)
		return nil
	}
	if p, err := o.progress(ctx, pod); err == nil {
		st.TranscodeProgress = shownProgress(p)
		if p.ShareSilent {
			st.Message = "waits, because the media share does not answer"
		}
	}
	return nil
}

// startTime is empty for a report, which leaves the original where it is.
func startTime(job *batchv1.Job) *metav1.Time {
	if isReport(job) {
		return nil
	}
	return &job.CreationTimestamp
}

// shortName fits into one line of kubectl. It cuts in the middle: the show is
// at the start, and the episode number is usually near the end.
func shortName(source string) string {
	const start, end = 25, 32
	name := []rune(source)
	if len(name) <= start+len("...")+end {
		return string(name)
	}
	return string(name[:start]) + "..." + string(name[len(name)-end:])
}

func shownProgress(p convert.Progress) v1alpha1.TranscodeProgress {
	out := v1alpha1.TranscodeProgress{
		ProgressPercent: min(max(p.Percent, 0), 100), Stage: p.Stage, FPS: int32(math.Round(p.FPS)),
	}
	if p.Speed > 0 {
		out.Speed = fmt.Sprintf("%.2fx", p.Speed)
	}
	if p.RemainingSeconds > 0 {
		out.Remaining = &metav1.Duration{Duration: time.Duration(p.RemainingSeconds) * time.Second}
	}
	return out
}

// ffmpegRuns reports whether the first container of a commandJob is at work. Kubernetes
// calls such a pod pending.
func ffmpegRuns(pod *corev1.Pod) bool {
	return slices.ContainsFunc(pod.Status.InitContainerStatuses, func(c corev1.ContainerStatus) bool {
		return c.Name == ffmpegName && c.State.Running != nil
	})
}

func waitingFor(pod *corev1.Pod) string {
	for _, c := range slices.Concat(pod.Status.InitContainerStatuses, pod.Status.ContainerStatuses) {
		if w := c.State.Waiting; w != nil && w.Message != "" {
			return w.Reason + ": " + w.Message
		}
	}
	for _, c := range pod.Status.Conditions {
		if c.Type == corev1.PodScheduled && c.Status == corev1.ConditionFalse {
			return "waiting for a node: " + c.Message
		}
	}
	return "starting"
}

func (o *Options) progress(ctx context.Context, pod *corev1.Pod) (convert.Progress, error) {
	var p convert.Progress
	if pod.Status.PodIP == "" {
		return p, fmt.Errorf("pod has no address")
	}
	url := "http://" + net.JoinHostPort(pod.Status.PodIP, strconv.Itoa(convert.ProgressPort)) + "/progress"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return p, err
	}
	resp, err := o.HTTP.Do(req)
	if err != nil {
		return p, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return p, fmt.Errorf("status %d", resp.StatusCode)
	}
	return p, json.NewDecoder(io.LimitReader(resp.Body, 1024)).Decode(&p)
}

func latestPod(ctx context.Context, live client.Reader, job *batchv1.Job) (*corev1.Pod, error) {
	var pods corev1.PodList
	if err := live.List(ctx, &pods, client.InNamespace(job.Namespace), client.MatchingLabels{batchv1.JobNameLabel: job.Name}); err != nil {
		return nil, err
	}
	if len(pods.Items) == 0 {
		return nil, nil
	}
	return new(slices.MaxFunc(pods.Items, func(a, b corev1.Pod) int {
		return a.CreationTimestamp.Compare(b.CreationTimestamp.Time)
	})), nil
}

// finish records the outcome of a Job that has ended.
func finish(ctx context.Context, live client.Reader, st *v1alpha1.TranscodeStatus, job *batchv1.Job, end *batchv1.JobCondition) error {
	pod, err := latestPod(ctx, live, job)
	if err != nil {
		return err
	}
	report := readReport(pod)
	*st = v1alpha1.TranscodeStatus{StartTime: startTime(job), CompletionTime: &end.LastTransitionTime}
	if pod != nil {
		st.Node = pod.Spec.NodeName
	}
	if end.Type == batchv1.JobFailed {
		st.Phase = v1alpha1.PhaseFailed
		st.Message = report.Error
		if st.Message == "" {
			st.Message = end.Message
		}
		return nil
	}
	if isReport(job) {
		st.Phase = v1alpha1.PhaseReported
		st.Message = "finished, but the report could not be read"
		if p := report.Preview; p != nil {
			st.Message = describePreview(p)
			st.Action, st.Output, st.Dropped, st.Warnings = p.Action, p.Output, p.Dropped, p.Warnings
			st.SourceVideo, st.OutputVideo = p.SourceVideo, p.OutputVideo
		}
		return nil
	}
	st.Phase = v1alpha1.PhaseSucceeded
	// A retry may find that the file was published already.
	if job.Labels[labelHold] != "" && (report.Result == nil || report.Result.Held) {
		st.Phase = v1alpha1.PhaseHeld
	}
	st.ProgressPercent = 100
	if res := report.Result; res != nil {
		st.Action, st.Output, st.Trash = res.Action, res.Output, res.Trash
		st.OutputBytes, st.SavedPercent = res.OutputBytes, int32(res.SavedPercent)
		st.VideoKept, st.Warnings = res.VideoKept, res.Warnings
		st.SourceVideo, st.OutputVideo = res.SourceVideo, res.OutputVideo
		st.Frames, st.AverageFPS = res.Frames, int32(math.Round(res.AverageFPS))
		st.CRF = res.CRF
		if v := res.VMAF; v != nil {
			st.VMAF, st.VMAFLow = fmt.Sprintf("%.1f", v.Mean), fmt.Sprintf("%.1f", v.Low)
		}
		st.Duration = &metav1.Duration{Duration: time.Duration(math.Round(res.Seconds)) * time.Second}
	} else {
		st.Message = "finished, but the result could not be read"
	}
	return nil
}

func describePreview(p *convert.Preview) string {
	switch p.Action {
	case convert.PreviewConvert:
		if len(p.Dropped) == 0 {
			return "would be converted"
		}
		return fmt.Sprintf("would be converted, without %d of its tracks", len(p.Dropped))
	case convert.PreviewMove:
		return "would be moved unchanged: " + p.Reason
	}
	return "would be refused: " + p.Reason
}

func readReport(pod *corev1.Pod) convert.Report {
	var rep convert.Report
	if pod == nil {
		return rep
	}
	for _, c := range slices.Concat(pod.Status.InitContainerStatuses, pod.Status.ContainerStatuses) {
		if c.Name != containerName && c.Name != ffmpegName || c.State.Terminated == nil {
			continue
		}
		if json.Unmarshal([]byte(c.State.Terminated.Message), &rep) != nil {
			rep = convert.Report{} // killed before it could write one
		}
		if rep.Error == "" && rep.Result == nil && c.State.Terminated.ExitCode != 0 {
			rep.Error = fmt.Sprintf("the container ended with %s, exit code %d", c.State.Terminated.Reason, c.State.Terminated.ExitCode)
			if c.State.Terminated.Reason == "OOMKilled" {
				rep.Error += "; it needs a higher resources.limits.memory"
				if c.Name == containerName {
					rep.Error += " in the profile"
				}
			} else if c.State.Terminated.ExitCode == convert.ExitCrash {
				rep.Error += "; the converter crashed, its log shows where"
			}
		}
	}
	return rep
}

// keepJobs is how long the logs of a finished conversion can be read. Its result is
// in the Transcode by then, and a Job with its pod is several times as large.
const keepJobs = time.Hour

// untilExpiry returns how long the Job of a finished Transcode still stays or, once
// that is gone, the Transcode itself, but not before the library has counted it. Failures stay with their logs until someone
// looks at them; otherwise the next scan would queue the same broken file again.
func (r *TranscodeReconciler) untilExpiry(t *v1alpha1.Transcode, hasJob bool) (left time.Duration, expires bool) {
	if t.Status.Phase == v1alpha1.PhaseFailed || t.Status.CompletionTime == nil {
		return 0, false
	}
	keep := r.Options.KeepSucceeded
	if hasJob {
		keep = min(keep, keepJobs)
	} else if _, counted := t.Annotations[v1alpha1.CountedAnnotation]; t.Status.Phase == v1alpha1.PhaseReported || !counted {
		return 0, false // the mark arrives as an event
	}
	return time.Until(t.Status.CompletionTime.Add(keep)), true
}

func (r *TranscodeReconciler) expire(ctx context.Context, t *v1alpha1.Transcode) (ctrl.Result, error) {
	job, err := r.job(ctx, t)
	if err != nil {
		return ctrl.Result{}, err
	}
	left, expires := r.untilExpiry(t, job != nil)
	switch {
	case !expires:
		return ctrl.Result{}, nil
	case left > 0:
		return ctrl.Result{RequeueAfter: left}, nil
	case job != nil:
		return ctrl.Result{}, deleteJob(ctx, r.Client, job) // its removal triggers the next call
	}
	return ctrl.Result{}, client.IgnoreNotFound(r.Delete(ctx, t))
}

// retry puts a failed or reported Transcode back into the queue. It returns false while
// the old Job is still being removed; its deletion triggers the next call.
func (r *TranscodeReconciler) retry(ctx context.Context, t *v1alpha1.Transcode) (bool, error) {
	if t.Status.Phase == v1alpha1.PhaseFailed || t.Status.Phase == v1alpha1.PhaseReported {
		job, err := r.job(ctx, t)
		if err != nil {
			return false, err
		}
		if job != nil {
			return false, deleteJob(ctx, r.Client, job)
		}
		before := t.DeepCopy()
		// Keep the start time: it marks that the file may be in the trash.
		t.Status = v1alpha1.TranscodeStatus{Phase: v1alpha1.PhasePending, StartTime: t.Status.StartTime}
		if err := r.Status().Patch(ctx, t, client.MergeFrom(before)); err != nil {
			return false, client.IgnoreNotFound(err)
		}
	}
	before := t.DeepCopy()
	delete(t.Annotations, v1alpha1.RetryAnnotation)
	if err := r.Patch(ctx, t, client.MergeFrom(before)); err != nil {
		return false, client.IgnoreNotFound(err)
	}
	return true, nil
}

func (r *TranscodeReconciler) announce(before, now *v1alpha1.Transcode) {
	if before.Status.Phase == now.Status.Phase {
		return
	}
	switch now.Status.Phase {
	case v1alpha1.PhaseSucceeded:
		observeFinished(now)
		r.Events.Eventf(now, nil, corev1.EventTypeNormal, "Succeeded", "Convert", "%s", describeSuccess(now.Spec.Source, now.Spec.SourceBytes, &now.Status))
	case v1alpha1.PhaseFailed:
		observeFinished(now)
		r.Events.Eventf(now, nil, corev1.EventTypeWarning, "Failed", "Convert", "%s: %.500s", now.Spec.Source, now.Status.Message)
	}
}

func describeSuccess(source string, bytes int64, st *v1alpha1.TranscodeStatus) string {
	if st.OutputBytes == 0 { // the result could not be read
		return fmt.Sprintf("%s: %s", source, st.Message)
	}
	if bytes == 0 { // the result is not a version of the source
		return fmt.Sprintf("%s: %s %s", source, st.Action, st.Output)
	}
	return fmt.Sprintf("%s: %s, %s", source, st.Action, convert.SizeChange(bytes, st.OutputBytes))
}

func (r *TranscodeReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		Named("transcode").
		For(&v1alpha1.Transcode{}).
		Owns(&batchv1.Job{}).
		Watches(&batchv1.Job{}, handler.EnqueueRequestsFromMapFunc(filesOfFolderJob)).
		Complete(r)
}
