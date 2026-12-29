package controller

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	"github.com/Toastyice/ffkube/api/v1alpha1"
	"github.com/Toastyice/ffkube/internal/convert"
)

// With publish: Folder, a conversion leaves its result in the staging folder, and the
// Transcode is Held. Once a scan finds that nothing is missing in a folder, the
// LibraryReconciler creates one Job that publishes all of it. The TranscodeReconciler
// reads the outcome from that Job.
//
// This Job needs no slot, because it only renames files. Waiting for one could take as long as
// the next conversion.

const (
	labelFolder = v1alpha1.Group + "/folder" // a hash of the library and the folder
	// annotationFiles lists the attempts that a folder Job publishes, see attempt.
	annotationFiles = v1alpha1.Group + "/files"
	folderJobPrefix = "publish-folder-"
)

// topFolder returns the folder that is published as a whole, or "" for a file without one.
func topFolder(source string) string {
	folder, _, ok := strings.Cut(source, "/")
	if !ok {
		return ""
	}
	return folder
}

func shortHash(parts ...string) string {
	sum := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return hex.EncodeToString(sum[:8])
}

func folderKey(library, folder string) string { return shortHash(library, folder) }

// attempt tells a conversion apart from an earlier one of the same file, whose result an older
// folder Job could not publish.
func attempt(t *v1alpha1.Transcode) string {
	var started int64
	if t.Status.StartTime != nil {
		started = t.Status.StartTime.Unix()
	}
	return t.Name + "@" + strconv.FormatInt(started, 10)
}

// waitsFor explains why the held files of a folder are not published yet, or returns "".
// It takes all Transcodes of the folder. Only a scan knows of files that are not queued yet.
func waitsFor(lib *v1alpha1.MediaLibrary, files []*v1alpha1.Transcode) string {
	if lib.Spec.Mode == v1alpha1.ModeReport {
		return "converted; it is published when the library's mode is Convert"
	}
	if lib.Spec.Suspend {
		return "converted; it is published when the library is no longer suspended"
	}
	if lib.Spec.Publish != v1alpha1.PublishFolder {
		return "" // the setting was changed meanwhile
	}
	files = slices.SortedFunc(slices.Values(files), func(a, b *v1alpha1.Transcode) int {
		return cmp.Or(cmp.Compare(a.Spec.Source, b.Spec.Source), cmp.Compare(a.Name, b.Name))
	})
	sources, results := map[string]bool{}, map[string]bool{}
	for _, t := range files {
		if t.Status.Phase == v1alpha1.PhaseHeld {
			sources[t.Spec.Source], results[resultOf(t, lib)] = true, true
		}
	}
	var failed *v1alpha1.Transcode
	for _, t := range files {
		switch phase := cmp.Or(t.Status.Phase, v1alpha1.PhasePending); {
		case phase == v1alpha1.PhaseFailed:
			if failed == nil && !sources[t.Spec.Source] { // else a newer version is held
				failed = t
			}
		case phase == v1alpha1.PhaseHeld || phase.Finished():
		case results[resultOf(t, lib)]:
			// It gets the same name as a held file, so it waits for that one, see candidates.
		default:
			return fmt.Sprintf("converted; waits for %s, which is %s", shortName(t.Spec.Source), phase)
		}
	}
	// Alone in its folder, it could be taken for the whole season.
	if failed != nil && len(sources) == 1 {
		return fmt.Sprintf("converted; the only one so far, because %s failed. Try that one again, or remove its file and its Transcode",
			shortName(failed.Spec.Source))
	}
	return ""
}

// publishFolders creates a Job for each folder that is complete. A refusal by Kubernetes,
// such as for a quota, is a message for the user, and the next scan tries again.
func (r *LibraryReconciler) publishFolders(ctx context.Context, lib *v1alpha1.MediaLibrary, found []foundFile) (refused string, err error) {
	var all v1alpha1.TranscodeList
	if err := r.List(ctx, &all, client.InNamespace(lib.Namespace), client.MatchingLabels{labelLibrary: lib.Name}, client.UnsafeDisableDeepCopy); err != nil {
		return "", err
	}
	ready := readyFolders(lib, all.Items, found)
	if len(ready) == 0 {
		return "", nil
	}
	var jobs batchv1.JobList
	if err := r.List(ctx, &jobs, client.InNamespace(lib.Namespace), client.HasLabels{labelFolder}, client.UnsafeDisableDeepCopy); err != nil {
		return "", err
	}
	for _, held := range ready {
		key := folderKey(lib.Name, topFolder(held[0].Spec.Source))
		if slices.ContainsFunc(jobs.Items, func(j batchv1.Job) bool { return j.Labels[labelFolder] == key && jobFinished(&j) == nil }) {
			continue
		}
		job, err := newFolderJob(r.Options, lib, held)
		if err != nil {
			return "", err
		}
		if err := controllerutil.SetControllerReference(lib, job, r.Scheme()); err != nil {
			return "", err
		}
		// The name follows from the files, so a Job that exists is the same one.
		if err := r.Create(ctx, job); apierrors.IsAlreadyExists(err) {
			continue
		} else if isRefusal(err) {
			refused = fmt.Sprintf("; cannot publish the folder %s: %v", topFolder(held[0].Spec.Source), err)
			continue
		} else if err != nil {
			return "", fmt.Errorf("publish folder %s: %w", topFolder(held[0].Spec.Source), err)
		}
		log.FromContext(ctx).Info("publishing", "folder", topFolder(held[0].Spec.Source), "files", len(held), "job", job.Name)
	}
	return refused, nil
}

// readyFolders returns the held files of each folder that waits for nothing.
func readyFolders(lib *v1alpha1.MediaLibrary, all []v1alpha1.Transcode, found []foundFile) [][]*v1alpha1.Transcode {
	files := map[string][]*v1alpha1.Transcode{}
	known := make(map[string]bool, len(all))
	for i := range all {
		t := &all[i]
		known[t.Name] = true
		if folder := topFolder(t.Spec.Source); folder != "" {
			files[folder] = append(files[folder], t)
		}
	}
	unknown := map[string]bool{} // folders with a file that is still changing or was just found
	if lib.Spec.Publish == v1alpha1.PublishFolder {
		for _, f := range found {
			if !known[f.name(lib.Name)] {
				unknown[topFolder(f.Source)] = true
			}
		}
	}
	var out [][]*v1alpha1.Transcode
	for folder, members := range files {
		var held []*v1alpha1.Transcode
		for _, t := range members {
			if t.Status.Phase == v1alpha1.PhaseHeld && t.DeletionTimestamp.IsZero() {
				held = append(held, t)
			}
		}
		if len(held) == 0 || unknown[folder] || waitsFor(lib, members) != "" {
			continue
		}
		slices.SortFunc(held, func(a, b *v1alpha1.Transcode) int { return cmp.Compare(a.Spec.Source, b.Spec.Source) })
		out = append(out, held)
	}
	return out
}

func newFolderJob(o *Options, lib *v1alpha1.MediaLibrary, held []*v1alpha1.Transcode) (*batchv1.Job, error) {
	claim, _, err := o.share(lib.Spec.Claim)
	if err != nil {
		return nil, err
	}
	media := func(p string) string { return path.Join(mediaMount, p) }
	args := []string{
		"publish-folder",
		"--input=" + media(lib.Spec.InputPath),
		"--output=" + media(lib.Spec.OutputPath),
		"--staging=" + media(lib.Spec.StagingPath),
		"--trash=" + media(lib.Spec.Trash.Path),
		"--report-file=/dev/termination-log",
		"--",
	}
	var attempts []string
	for _, t := range held {
		args = append(args, t.Spec.Source)
		attempts = append(attempts, attempt(t))
	}
	for i := range args {
		args[i] = escape(args[i])
	}
	files := strings.Join(attempts, ",")
	c := conversion{
		name: folderJobPrefix + shortHash(files), namespace: lib.Namespace, claim: claim,
		// Without the label of conversions, or it would take a slot.
		labels: map[string]string{labelFolder: folderKey(lib.Name, topFolder(held[0].Spec.Source))},
	}
	resources := corev1.ResourceRequirements{
		Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("50m"), corev1.ResourceMemory: resource.MustParse("64Mi")},
		Limits:   corev1.ResourceList{corev1.ResourceMemory: resource.MustParse("256Mi")},
	}
	job := o.job(c, 1<<20, nil, container(containerName, o.Image, args, resources, []corev1.VolumeMount{writable}))
	job.Annotations = map[string]string{annotationFiles: files}
	job.Spec.TTLSecondsAfterFinished = ptr.To(int32(keepJobs.Seconds()))
	// Any node for conversions can reach the share.
	job.Spec.Template.Spec.Affinity = &corev1.Affinity{NodeAffinity: &corev1.NodeAffinity{
		RequiredDuringSchedulingIgnoredDuringExecution: o.nodesWithSlot("0", o.perNode() > 0),
	}}
	return job, nil
}

// filesOfFolderJob wakes the Transcodes that wait for a folder Job.
func filesOfFolderJob(_ context.Context, job client.Object) []reconcile.Request {
	files := job.GetAnnotations()[annotationFiles]
	if files == "" {
		return nil
	}
	var out []reconcile.Request
	for a := range strings.SplitSeq(files, ",") {
		name, _, _ := strings.Cut(a, "@")
		out = append(out, reconcile.Request{NamespacedName: types.NamespacedName{Namespace: job.GetNamespace(), Name: name}})
	}
	return out
}

// folderJob returns the Job that publishes a held file, or nil.
func (r *TranscodeReconciler) folderJob(ctx context.Context, t *v1alpha1.Transcode) (*batchv1.Job, error) {
	var jobs batchv1.JobList
	if err := r.List(ctx, &jobs, client.InNamespace(t.Namespace),
		client.MatchingLabels{labelFolder: folderKey(t.Spec.Library, topFolder(t.Spec.Source))}); err != nil {
		return nil, err
	}
	var newest *batchv1.Job
	for i := range jobs.Items {
		j := &jobs.Items[i]
		if slices.Contains(strings.Split(j.Annotations[annotationFiles], ","), attempt(t)) &&
			(newest == nil || newest.CreationTimestamp.Before(&j.CreationTimestamp)) {
			newest = j
		}
	}
	return newest, nil
}

// held follows a converted file until it is published.
func (r *TranscodeReconciler) held(ctx context.Context, t *v1alpha1.Transcode) (ctrl.Result, error) {
	job, err := r.folderJob(ctx, t)
	if err != nil {
		return ctrl.Result{}, err
	}
	if job == nil || jobFinished(job) == nil {
		return ctrl.Result{RequeueAfter: time.Minute}, r.whyHeld(ctx, t, job)
	}
	end := jobFinished(job)
	pod, err := latestPod(ctx, r.Live, job)
	if err != nil {
		return ctrl.Result{}, err
	}
	published(&t.Status, readReport(pod), end, convert.FileKey(t.Spec.Source))
	return ctrl.Result{}, nil
}

// published records the outcome of a folder Job for one of its files.
func published(st *v1alpha1.TranscodeStatus, report convert.Report, end *batchv1.JobCondition, key string) {
	problem := ""
	if end.Type == batchv1.JobFailed {
		problem = cmp.Or(report.Error, end.Message, "the Job failed")
	} else if report.Folder != nil {
		if reason, failed := report.Folder.Failed[key]; failed {
			problem = cmp.Or(reason, "see the log of the Job "+folderJobPrefix+"...")
		}
	}
	if problem != "" {
		*st = v1alpha1.TranscodeStatus{Phase: v1alpha1.PhaseFailed, Node: st.Node, StartTime: st.StartTime,
			Message: "converted, but not published: " + problem}
	} else {
		st.Phase, st.Message = v1alpha1.PhaseSucceeded, ""
		if report.Folder == nil || st.OutputBytes == 0 {
			st.Message = "finished, but the result could not be read"
		}
	}
	st.CompletionTime = &end.LastTransitionTime
}

// whyHeld sets the message of a held file. The Job is nil as long as the folder waits.
func (r *TranscodeReconciler) whyHeld(ctx context.Context, t *v1alpha1.Transcode, job *batchv1.Job) error {
	if job != nil {
		t.Status.Message = "converted; its folder is being published"
		return nil
	}
	var lib v1alpha1.MediaLibrary
	if err := r.Get(ctx, client.ObjectKey{Namespace: t.Namespace, Name: t.Spec.Library}, &lib); err != nil {
		return client.IgnoreNotFound(err)
	}
	var all v1alpha1.TranscodeList
	if err := r.List(ctx, &all, client.InNamespace(t.Namespace), client.MatchingLabels{labelLibrary: lib.Name}, client.UnsafeDisableDeepCopy); err != nil {
		return err
	}
	var files []*v1alpha1.Transcode
	for i := range all.Items {
		if topFolder(all.Items[i].Spec.Source) == topFolder(t.Spec.Source) {
			files = append(files, &all.Items[i])
		}
	}
	t.Status.Message = cmp.Or(waitsFor(&lib, files), "converted; published after a scan that finds nothing new in its folder")
	return nil
}
