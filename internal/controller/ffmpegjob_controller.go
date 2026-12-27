package controller

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/tools/events"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/Toastyice/ffkube/api/v1alpha1"
	"github.com/Toastyice/ffkube/internal/profile"
)

// FFmpegJobReconciler looks for the file of an FFmpegJob, and then copies what happens to
// its Job into the status. The QueueReconciler starts it.
type FFmpegJobReconciler struct {
	client.Client
	Live    client.Reader // see QueueReconciler
	Events  events.EventRecorder
	Options *Options
	Refused *refusals

	// Only touched by the single worker of this controller.
	shares map[string]*shareScan // by claim
}

func (r *FFmpegJobReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	var j v1alpha1.FFmpegJob
	if err := r.Live.Get(ctx, req.NamespacedName, &j); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	if !j.DeletionTimestamp.IsZero() {
		return ctrl.Result{}, nil // its Job is removed by Kubernetes
	}
	if _, retry := j.Annotations[v1alpha1.RetryAnnotation]; retry {
		if done, err := r.retry(ctx, &j); err != nil || !done {
			return ctrl.Result{}, err
		}
	}
	before := j.DeepCopy()
	result, err := r.sync(ctx, &j)
	if err != nil {
		return ctrl.Result{}, err
	}
	j.Status.File = shortName(mainInput(&j.Spec))
	if !equality.Semantic.DeepEqual(before.Status, j.Status) {
		if err := r.Status().Patch(ctx, &j, client.MergeFrom(before)); err != nil {
			return ctrl.Result{}, client.IgnoreNotFound(err)
		}
		r.announce(before, &j)
	}
	return result, nil
}

func (r *FFmpegJobReconciler) sync(ctx context.Context, j *v1alpha1.FFmpegJob) (ctrl.Result, error) {
	st := &j.Status
	job, err := ownJob(ctx, r.Live, j, ffmpegJobPrefix+j.Name)
	if errors.Is(err, errForeignJob) && !st.Phase.Finished() {
		// Usually it is being removed, after an FFmpegJob was deleted and created again.
		*st = v1alpha1.FFmpegJobStatus{TranscodeStatus: v1alpha1.TranscodeStatus{Phase: v1alpha1.PhasePending, Message: "waits, because the " + err.Error()}}
		return ctrl.Result{RequeueAfter: r.Options.PollInterval}, nil
	} else if errors.Is(err, errForeignJob) {
		return ctrl.Result{}, nil
	} else if err != nil {
		return ctrl.Result{}, err
	}
	if st.Phase.Finished() {
		return r.expire(ctx, j, job)
	}
	var end *batchv1.JobCondition
	if job != nil {
		end = jobFinished(job)
	}
	switch {
	case end != nil:
		return ctrl.Result{}, finish(ctx, r.Live, &st.TranscodeStatus, job, end)
	case job == nil && j.Spec.Suspend:
		*st = v1alpha1.FFmpegJobStatus{TranscodeStatus: v1alpha1.TranscodeStatus{Phase: v1alpha1.PhaseSuspended}}
	case job == nil:
		problem, err := r.prepare(ctx, j)
		if err != nil {
			return ctrl.Result{}, err
		}
		st.TranscodeStatus = v1alpha1.TranscodeStatus{Phase: v1alpha1.PhasePending, Message: problem}
		return ctrl.Result{RequeueAfter: time.Minute}, nil
	case !job.DeletionTimestamp.IsZero():
		st.Message = "stopping"
	case j.Spec.Suspend:
		st.Message = "stopping"
		return ctrl.Result{}, deleteJob(ctx, r.Client, job)
	default:
		return ctrl.Result{RequeueAfter: r.Options.PollInterval}, r.Options.follow(ctx, r.Live, &st.TranscodeStatus, job)
	}
	return ctrl.Result{}, nil
}

// prepare looks whether the conversion could start, and notes the version of the file for
// it. Otherwise it explains what is missing. That may appear later, so it is no failure.
func (r *FFmpegJobReconciler) prepare(ctx context.Context, j *v1alpha1.FFmpegJob) (problem string, err error) {
	j.Status.SourceBytes, j.Status.SourceModTime = 0, nil
	claim, root, err := r.Options.share(j.Spec.Claim)
	if err != nil {
		return err.Error(), nil
	}
	var libs v1alpha1.MediaLibraryList
	if err := r.List(ctx, &libs, client.InNamespace(j.Namespace)); err != nil {
		return "", err
	}
	if err := checkFFmpegJob(j, libs.Items); err != nil {
		return err.Error(), nil
	}
	prof, problem, err := r.checkMode(ctx, j)
	if err != nil || problem != "" {
		return problem, err
	}
	if r.shares == nil {
		r.shares = map[string]*shareScan{}
	}
	if r.shares[claim] == nil {
		r.shares[claim] = &shareScan{}
	}
	var bytes int64
	var modTime time.Time
	for _, name := range slices.Sorted(maps.Keys(j.Spec.Inputs)) {
		file, problem, err := findFile(ctx, r.shares[claim], root, string(j.Spec.Inputs[name]))
		if err != nil || problem != "" {
			return problem, err
		}
		if bytes += file.Size; file.ModTime.After(modTime) {
			modTime = file.ModTime
		}
	}
	var nodes corev1.NodeList
	if err := r.List(ctx, &nodes, client.UnsafeDisableDeepCopy); err != nil {
		return "", err
	}
	needs := r.Options.needs(j, prof, bytes).Requests
	if none := noNodeFor(r.Options.converting(nodes.Items), needs); none != "" {
		return none, nil
	}
	// Kubernetes stores whole seconds.
	j.Status.SourceBytes, j.Status.SourceModTime = bytes, new(metav1.NewTime(modTime.Truncate(time.Second)))
	return r.Refused.reason(j.UID), nil
}

// checkMode returns the profile, or nil if there are args instead.
func (r *FFmpegJobReconciler) checkMode(ctx context.Context, j *v1alpha1.FFmpegJob) (prof *v1alpha1.TranscodeProfile, problem string, err error) {
	if j.Spec.ProfileRef == nil {
		if !r.Options.AllowArgs {
			return nil, errNoArgs.Error(), nil
		}
		if _, err := fillIn(j.Spec.Args, j.Spec.Inputs); err != nil {
			return nil, err.Error(), nil
		}
		return nil, "", nil
	}
	prof = &v1alpha1.TranscodeProfile{}
	if err := r.Get(ctx, client.ObjectKey{Namespace: j.Namespace, Name: j.Spec.ProfileRef.Name}, prof); apierrors.IsNotFound(err) {
		return nil, fmt.Sprintf("profile %s does not exist", j.Spec.ProfileRef.Name), nil
	} else if err != nil {
		return nil, "", err
	}
	if err := profile.Prepare(&prof.Spec); err != nil {
		return nil, fmt.Sprintf("profile %s: %v", prof.Name, err), nil
	}
	return prof, "", nil
}

// expire removes the Job of a success. The FFmpegJob itself stays until someone deletes
// it: if it came from Git, Flux would create it again, and the conversion would repeat.
func (r *FFmpegJobReconciler) expire(ctx context.Context, j *v1alpha1.FFmpegJob, job *batchv1.Job) (ctrl.Result, error) {
	if job == nil || j.Status.Phase == v1alpha1.PhaseFailed || j.Status.CompletionTime == nil {
		return ctrl.Result{}, nil // the log of a failure stays
	}
	if left := time.Until(j.Status.CompletionTime.Add(min(r.Options.KeepSucceeded, keepJobs))); left > 0 {
		return ctrl.Result{RequeueAfter: left}, nil
	}
	return ctrl.Result{}, deleteJob(ctx, r.Client, job)
}

// retry works like that of the TranscodeReconciler.
func (r *FFmpegJobReconciler) retry(ctx context.Context, j *v1alpha1.FFmpegJob) (bool, error) {
	if j.Status.Phase == v1alpha1.PhaseFailed {
		job, err := ownJob(ctx, r.Live, j, ffmpegJobPrefix+j.Name)
		if err != nil {
			return false, err
		}
		if job != nil {
			return false, deleteJob(ctx, r.Client, job) // its removal triggers the next call
		}
		before := j.DeepCopy()
		j.Status = v1alpha1.FFmpegJobStatus{TranscodeStatus: v1alpha1.TranscodeStatus{Phase: v1alpha1.PhasePending}}
		if err := r.Status().Patch(ctx, j, client.MergeFrom(before)); err != nil {
			return false, client.IgnoreNotFound(err)
		}
	}
	before := j.DeepCopy()
	delete(j.Annotations, v1alpha1.RetryAnnotation)
	if err := r.Patch(ctx, j, client.MergeFrom(before)); err != nil {
		return false, client.IgnoreNotFound(err)
	}
	return true, nil
}

func (r *FFmpegJobReconciler) announce(before, now *v1alpha1.FFmpegJob) {
	if before.Status.Phase == now.Status.Phase {
		return
	}
	switch now.Status.Phase {
	case v1alpha1.PhaseSucceeded:
		observeFFmpegJobFinished(&now.Status.TranscodeStatus)
		bytes := now.Status.SourceBytes
		if now.Spec.ProfileRef == nil {
			bytes = 0 // a clip or a picture says nothing about saved space
		}
		r.Events.Eventf(now, nil, corev1.EventTypeNormal, "Succeeded", "Convert", "%s", describeSuccess(mainInput(&now.Spec), bytes, &now.Status.TranscodeStatus))
	case v1alpha1.PhaseFailed:
		observeFFmpegJobFinished(&now.Status.TranscodeStatus)
		r.Events.Eventf(now, nil, corev1.EventTypeWarning, "Failed", "Convert", "%s: %.500s", mainInput(&now.Spec), now.Status.Message)
	}
}

func (r *FFmpegJobReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		Named("ffmpegjob").
		For(&v1alpha1.FFmpegJob{}).
		Owns(&batchv1.Job{}).
		Complete(r)
}
