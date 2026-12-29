package controller

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"maps"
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
// It takes all Transcodes of the folder, and the held results of all libraries. Only a scan
// knows of files that are not queued yet.
func waitsFor(lib *v1alpha1.MediaLibrary, files []*v1alpha1.Transcode, taken map[string]bool) string {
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
	held := 0
	for _, t := range files {
		if t.Status.Phase == v1alpha1.PhaseHeld {
			held++
		}
	}
	var failed *v1alpha1.Transcode
	for _, t := range files {
		switch phase := cmp.Or(t.Status.Phase, v1alpha1.PhasePending); {
		case phase == v1alpha1.PhaseFailed:
			if failed == nil && !replacedSince(t, files) {
				failed = t
			}
		case phase == v1alpha1.PhaseHeld && t.Spec.Suspend:
			return fmt.Sprintf("converted; waits for %s, which is suspended", shortName(t.Spec.Source))
		case phase == v1alpha1.PhaseHeld || phase.Finished():
		case taken[resultOf(t, lib)]:
			// It gets the same name as a held file, so it waits for that one, see candidates.
		default:
			return fmt.Sprintf("converted; waits for %s, which is %s", shortName(t.Spec.Source), phase)
		}
	}
	// Alone in its folder, it could be taken for the complete folder.
	if failed != nil && held == 1 {
		return fmt.Sprintf("converted; the only one so far, because %s failed. Try that one again, or remove its file and its Transcode",
			shortName(failed.Spec.Source))
	}
	return ""
}

// replacedSince reports whether there is a newer entry for the same source.
func replacedSince(t *v1alpha1.Transcode, files []*v1alpha1.Transcode) bool {
	return slices.ContainsFunc(files, func(other *v1alpha1.Transcode) bool {
		return other.Spec.Source == t.Spec.Source && t.CreationTimestamp.Before(&other.CreationTimestamp)
	})
}

// heldResults returns what held files of all libraries will be called.
func heldResults(all []v1alpha1.Transcode, libs []v1alpha1.MediaLibrary) map[string]bool {
	byName := make(map[string]*v1alpha1.MediaLibrary, len(libs))
	for i := range libs {
		byName[libs[i].Name] = &libs[i]
	}
	out := map[string]bool{}
	for i := range all {
		if t := &all[i]; t.Status.Phase == v1alpha1.PhaseHeld {
			out[resultOf(t, byName[t.Spec.Library])] = true
		}
	}
	return out
}

// publishFolders creates a Job for each folder that is complete. A refusal by Kubernetes,
// such as for a quota, is a message for the user, and the next scan tries again.
func (r *LibraryReconciler) publishFolders(ctx context.Context, lib *v1alpha1.MediaLibrary, libs []v1alpha1.MediaLibrary, found *scanned) (refused string, err error) {
	var all v1alpha1.TranscodeList
	if err := r.List(ctx, &all, client.InNamespace(lib.Namespace), client.UnsafeDisableDeepCopy); err != nil {
		return "", err
	}
	ready := readyFolders(lib, all.Items, found, heldResults(all.Items, libs))
	if len(ready) == 0 {
		return "", nil
	}
	var jobs batchv1.JobList
	if err := r.List(ctx, &jobs, client.InNamespace(lib.Namespace), client.HasLabels{labelFolder}, client.UnsafeDisableDeepCopy); err != nil {
		return "", err
	}
	for _, held := range ready {
		if hasFolderJob(lib, held, jobs.Items) {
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

// hasFolderJob reports whether a Job works on the folder, or has published one of the files
// and the TranscodeReconciler did not get to it yet.
func hasFolderJob(lib *v1alpha1.MediaLibrary, held []*v1alpha1.Transcode, jobs []batchv1.Job) bool {
	key := folderKey(lib.Name, topFolder(held[0].Spec.Source))
	return slices.ContainsFunc(jobs, func(j batchv1.Job) bool {
		return j.Labels[labelFolder] == key && (jobFinished(&j) == nil ||
			slices.ContainsFunc(held, func(t *v1alpha1.Transcode) bool { return publishes(&j, t) }))
	})
}

func publishes(folderJob *batchv1.Job, t *v1alpha1.Transcode) bool {
	return slices.Contains(strings.Split(folderJob.Annotations[annotationFiles], ","), attempt(t))
}

// readyFolders returns the held files of each folder that waits for nothing.
func readyFolders(lib *v1alpha1.MediaLibrary, all []v1alpha1.Transcode, found *scanned, taken map[string]bool) [][]*v1alpha1.Transcode {
	files := map[string][]*v1alpha1.Transcode{}
	present := make(map[string]bool, len(found.files))
	for _, f := range found.files {
		present[f.name(lib.Name)] = true
	}
	known := make(map[string]bool, len(all))
	for i := range all {
		t := &all[i]
		if t.Spec.Library != lib.Name || outdated(t, present[t.Name], lib.Spec.Mode) {
			continue // the same scan has just removed it, and the next one may queue the file again
		}
		known[t.Name] = t.DeletionTimestamp.IsZero()
		if folder := topFolder(t.Spec.Source); folder != "" {
			files[folder] = append(files[folder], t)
		}
	}
	unknown := map[string]bool{} // folders with a file that is still changing or was just found
	if lib.Spec.Publish == v1alpha1.PublishFolder {
		unknown = maps.Clone(found.arriving)
		if unknown == nil {
			unknown = map[string]bool{}
		}
		for _, f := range found.files {
			if !known[f.name(lib.Name)] {
				unknown[topFolder(f.Source)] = true
			}
		}
	}
	var out [][]*v1alpha1.Transcode
	for folder, members := range files {
		var held []*v1alpha1.Transcode
		for _, t := range members {
			if t.Status.Phase == v1alpha1.PhaseHeld && t.DeletionTimestamp.IsZero() && !t.Spec.Suspend {
				held = append(held, t)
			}
		}
		if len(held) == 0 || unknown[folder] || waitsFor(lib, members, taken) != "" {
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

// folderJob returns the Job that publishes a held file, or nil. If there are several, one that
// has finished knows the outcome.
func (r *TranscodeReconciler) folderJob(ctx context.Context, t *v1alpha1.Transcode) (*batchv1.Job, error) {
	var jobs batchv1.JobList
	if err := r.List(ctx, &jobs, client.InNamespace(t.Namespace),
		client.MatchingLabels{labelFolder: folderKey(t.Spec.Library, topFolder(t.Spec.Source))}); err != nil {
		return nil, err
	}
	var out *batchv1.Job
	for i := range jobs.Items {
		if j := &jobs.Items[i]; publishes(j, t) && (out == nil || jobFinished(j) != nil) {
			out = j
		}
	}
	return out, nil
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
		problem = "converted, but not published: " + cmp.Or(report.Error, end.Message, "the Job failed")
	} else if report.Folder == nil {
		// Some files may have failed. The next attempt finds out without converting again.
		problem = "converted, but it is not known whether it was published; try again to find out"
	} else {
		if reason, failed := report.Folder.Failed[key]; failed {
			problem = "converted, but not published: " + cmp.Or(reason, "see the log of the Job "+folderJobPrefix+"...")
		}
	}
	if problem != "" {
		*st = v1alpha1.TranscodeStatus{Phase: v1alpha1.PhaseFailed, Node: st.Node, StartTime: st.StartTime,
			Message: problem}
	} else {
		st.Phase, st.Message = v1alpha1.PhaseSucceeded, ""
		if st.OutputBytes == 0 {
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
	if err := r.List(ctx, &all, client.InNamespace(t.Namespace), client.UnsafeDisableDeepCopy); err != nil {
		return err
	}
	var libs v1alpha1.MediaLibraryList
	if err := r.List(ctx, &libs, client.InNamespace(t.Namespace)); err != nil {
		return err
	}
	var files []*v1alpha1.Transcode
	for i := range all.Items {
		if all.Items[i].Spec.Library == lib.Name && topFolder(all.Items[i].Spec.Source) == topFolder(t.Spec.Source) {
			files = append(files, &all.Items[i])
		}
	}
	t.Status.Message = waitsFor(&lib, files, heldResults(all.Items, libs.Items))
	if t.Status.Message == "" && t.Spec.Suspend {
		t.Status.Message = "converted; suspended"
	} else if t.Status.Message == "" {
		t.Status.Message = "converted; published once a scan finds no new, empty or too young file in its folder"
	}
	return nil
}
