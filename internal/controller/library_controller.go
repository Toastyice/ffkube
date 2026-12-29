package controller

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"time"

	batchv1 "k8s.io/api/batch/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	"github.com/Toastyice/ffkube/api/v1alpha1"
	"github.com/Toastyice/ffkube/internal/profile"
)

// A variable so that tests can be faster.
var minScanInterval = 5 * time.Second

func isNotExist(err error) bool { return errors.Is(err, fs.ErrNotExist) }

type LibraryReconciler struct {
	client.Client
	Options *Options

	// Only touched by the single worker of this controller.
	files  map[types.NamespacedName]settler
	shares map[string]*shareScan // by claim, so that one hung share does not stop the others
}

func (r *LibraryReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	var lib v1alpha1.MediaLibrary
	if err := r.Get(ctx, req.NamespacedName, &lib); err != nil {
		if apierrors.IsNotFound(err) {
			delete(r.files, req.NamespacedName)
			forgetLibrary(req.Name)
		}
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	if !lib.DeletionTimestamp.IsZero() {
		return ctrl.Result{}, nil
	}
	// Also for a library that is suspended or whose folders cannot be read.
	if err := r.count(ctx, &lib); err != nil {
		return ctrl.Result{}, fmt.Errorf("statistics: %w", err)
	}
	before := lib.DeepCopy()
	reason, message, err := r.sync(ctx, &lib)
	if err != nil {
		return ctrl.Result{}, err
	}
	status := metav1.ConditionTrue
	// A suspended library is in the state the user asked for. Flux would wait
	// for one that is not ready.
	if reason != "Scanning" && reason != "Suspended" {
		status = metav1.ConditionFalse
	}
	meta.SetStatusCondition(&lib.Status.Conditions, metav1.Condition{
		Type: v1alpha1.ConditionReady, Status: status, Reason: reason, Message: message, ObservedGeneration: lib.Generation,
	})
	if err := r.Status().Patch(ctx, &lib, client.MergeFrom(before)); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	return ctrl.Result{RequeueAfter: max(lib.Spec.ScanInterval.Duration, minScanInterval)}, nil
}

// sync returns the reason and message for the Ready condition. Every reason
// except Scanning and Suspended is a problem.
func (r *LibraryReconciler) sync(ctx context.Context, lib *v1alpha1.MediaLibrary) (reason, message string, err error) {
	if lib.Spec.Suspend {
		return "Suspended", "suspended", nil
	}
	claim, media, err := r.Options.share(lib.Spec.Claim)
	if err != nil {
		return "InvalidClaim", err.Error(), nil
	}
	if err := checkPaths(&lib.Spec); err != nil {
		return "InvalidPaths", err.Error(), nil
	}
	var libs v1alpha1.MediaLibraryList
	if err := r.List(ctx, &libs, client.InNamespace(lib.Namespace)); err != nil {
		return "", "", err
	}
	if err := checkOverlap(lib, libs.Items); err != nil {
		return "InvalidPaths", err.Error(), nil
	}
	var prof v1alpha1.TranscodeProfile
	err = r.Get(ctx, types.NamespacedName{Namespace: lib.Namespace, Name: lib.Spec.ProfileRef.Name}, &prof)
	if apierrors.IsNotFound(err) {
		return "ProfileNotFound", fmt.Sprintf("profile %s does not exist", lib.Spec.ProfileRef.Name), nil
	} else if err != nil {
		return "", "", err
	}
	if err := profile.Prepare(&prof.Spec); err != nil {
		return "InvalidProfile", err.Error(), nil
	}

	exclude, err := newExcluder(lib.Spec.Exclude)
	if err != nil {
		return "InvalidExclude", err.Error(), nil
	}
	open, err := mayStart(&lib.Spec, time.Now())
	if err != nil {
		return "InvalidSchedule", err.Error(), nil
	}
	root, spec := filepath.Join(media, lib.Spec.InputPath), lib.Spec.DeepCopy() // a stuck scan may outlive lib
	if r.shares[claim] == nil {
		if r.shares == nil {
			r.shares = map[string]*shareScan{}
		}
		r.shares[claim] = &shareScan{}
	}
	found, err := r.shares[claim].run(ctx, func(ctx context.Context, step func()) (*scanned, error) {
		return scan(ctx, root, spec, exclude, time.Now(), step)
	})
	if errors.Is(err, errShareSilent) {
		return "ShareNotAnswering", err.Error(), nil
	} else if err != nil {
		if ctx.Err() != nil {
			return "", "", ctx.Err()
		}
		return "ScanFailed", err.Error(), nil
	}
	lib.Status.Files = int32(len(found.files))
	if err := r.queue(ctx, lib, found.files); err != nil {
		return "", "", err
	}
	refused, err := r.publishFolders(ctx, lib, libs.Items, found)
	if err != nil {
		return "", "", err
	}
	var jobs batchv1.JobList
	if err := r.List(ctx, &jobs, client.InNamespace(lib.Namespace), client.MatchingLabels{labelLibrary: lib.Name}, client.UnsafeDisableDeepCopy); err != nil {
		return "", "", err
	}
	running := conversionsByLibrary(jobs.Items)[lib.Name]
	message = "scanning"
	if lib.Spec.Mode == v1alpha1.ModeReport {
		message = "only reporting, no file is changed"
	} else if !open {
		// Not in each Transcode: thousands would change with every window.
		message = "scanning, conversions start again " + nextStart(&lib.Spec, time.Now()).Format("Monday 15:04 MST")
	} else if atLimit(&lib.Spec, running) {
		// Not in each Transcode either, for the same reason.
		message = fmt.Sprintf("scanning, %d running and maxConversions is %d", running, lib.Spec.MaxConversions)
	}
	return "Scanning", message + found.message() + refused, nil
}

// outdated finds entries whose file was removed or replaced, and reports of a
// library that now converts; the next scan queues those files again. Anything
// that ever started stays: its original may already be in the trash.
func outdated(t *v1alpha1.Transcode, present bool, mode v1alpha1.LibraryMode) bool {
	if t.Status.StartTime != nil {
		return false
	}
	reported := t.Status.Phase.Finished() // also a report that failed
	return !present && (reported || t.Status.Phase == v1alpha1.PhasePending) || reported && mode != v1alpha1.ModeReport
}

func (r *LibraryReconciler) queue(ctx context.Context, lib *v1alpha1.MediaLibrary, found []foundFile) error {
	// Without a copy, because there can be thousands. Nothing here changes them.
	var existing v1alpha1.TranscodeList
	if err := r.List(ctx, &existing, client.InNamespace(lib.Namespace), client.MatchingLabels{labelLibrary: lib.Name}, client.UnsafeDisableDeepCopy); err != nil {
		return err
	}
	known := make(map[string]bool, len(existing.Items))
	for _, t := range existing.Items {
		known[t.Name] = true
	}
	present := make(map[string]bool, len(found))
	sources := make(map[string]bool, len(found))
	for _, f := range found {
		present[f.name(lib.Name)], sources[f.Source] = true, true
	}

	// This comes before adding new entries, so that an old and a new version
	// of one file do not wait side by side.
	for i := range existing.Items {
		t := &existing.Items[i]
		// A held file has started, but its original is still in the input folder. Without one,
		// it is just being published.
		replaced := t.Status.Phase == v1alpha1.PhaseHeld && !present[t.Name] && sources[t.Spec.Source]
		if !replaced && !outdated(t, present[t.Name], lib.Spec.Mode) {
			continue
		}
		// The resource version makes this fail if it was started meanwhile,
		// and the scan is then repeated.
		err := r.Delete(ctx, t, client.Preconditions{UID: &t.UID, ResourceVersion: &t.ResourceVersion})
		if client.IgnoreNotFound(err) != nil {
			return fmt.Errorf("remove outdated %s: %w", t.Name, err)
		}
	}

	if r.files == nil {
		r.files = map[types.NamespacedName]settler{}
	}
	key := client.ObjectKeyFromObject(lib)
	if r.files[key] == nil {
		r.files[key] = settler{}
	}
	for _, f := range r.files[key].settled(found, lib.Spec.SettleTime.Duration, time.Now()) {
		name := f.name(lib.Name)
		if known[name] {
			continue
		}
		t := &v1alpha1.Transcode{
			ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: lib.Namespace, Labels: map[string]string{labelLibrary: lib.Name},
				Finalizers: []string{v1alpha1.JobFinalizer}},
			Spec: v1alpha1.TranscodeSpec{
				Library: lib.Name, Source: f.Source, SourceBytes: f.Size, SourceModTime: metav1.NewTime(f.ModTime),
			},
		}
		if err := controllerutil.SetControllerReference(lib, t, r.Scheme()); err != nil {
			return err
		}
		if err := r.Create(ctx, t); err != nil && !apierrors.IsAlreadyExists(err) {
			return err
		}
		log.FromContext(ctx).Info("queued", "file", f.Source, "transcode", name)
	}
	return nil
}

func (r *LibraryReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		Named("library").
		For(&v1alpha1.MediaLibrary{}, builder.WithPredicates(predicate.GenerationChangedPredicate{})).
		Watches(&v1alpha1.TranscodeProfile{}, handler.EnqueueRequestsFromMapFunc(func(ctx context.Context, p client.Object) []reconcile.Request {
			var libs v1alpha1.MediaLibraryList
			if err := r.List(ctx, &libs, client.InNamespace(p.GetNamespace())); err != nil {
				return nil
			}
			var out []reconcile.Request
			for _, l := range libs.Items {
				if l.Spec.ProfileRef.Name == p.GetName() {
					out = append(out, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(&l)})
				}
			}
			return out
		})).
		Complete(r)
}
