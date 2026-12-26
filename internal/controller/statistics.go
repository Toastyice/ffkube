package controller

import (
	"context"
	"fmt"
	"math"
	"slices"

	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/Toastyice/ffkube/api/v1alpha1"
	"github.com/Toastyice/ffkube/internal/convert"
)

// maxCounting limits the size of the status. More files wait for the next scan.
const maxCounting = 1000

// count adds finished files to the totals of the library, each exactly once.
//
// The totals and the marks are in different objects, which cannot change together.
// So the totals are saved with the list of files that are new in them, and the marks
// follow. If the operator stops in between, the list prevents counting them again.
func (r *LibraryReconciler) count(ctx context.Context, lib *v1alpha1.MediaLibrary) error {
	var all v1alpha1.TranscodeList
	if err := r.List(ctx, &all, client.InNamespace(lib.Namespace), client.MatchingLabels{labelLibrary: lib.Name}, client.UnsafeDisableDeepCopy); err != nil {
		return err
	}
	next, unmarked := addFinished(lib.Status.Statistics, all.Items)
	if !slices.Equal(next.Counting, lib.Status.Statistics.Counting) {
		before := lib.DeepCopy()
		lib.Status.Statistics = next
		// The lock refuses totals that are based on an old copy from the cache.
		if err := r.Status().Patch(ctx, lib, client.MergeFromWithOptions(before, client.MergeFromWithOptimisticLock{})); err != nil {
			return client.IgnoreNotFound(err)
		}
	}
	observeLibrary(lib.Name, &lib.Status.Statistics)
	for _, t := range unmarked {
		marked := t.DeepCopy()
		if marked.Annotations == nil {
			marked.Annotations = map[string]string{}
		}
		marked.Annotations[v1alpha1.CountedAnnotation] = "true"
		if err := r.Patch(ctx, marked, client.MergeFrom(t)); client.IgnoreNotFound(err) != nil {
			return err
		}
	}
	return nil
}

// addFinished returns the new totals and the entries to mark. Whoever has a mark, or
// no longer exists, leaves the list.
func addFinished(s v1alpha1.LibraryStatistics, all []v1alpha1.Transcode) (v1alpha1.LibraryStatistics, []*v1alpha1.Transcode) {
	counted := make(map[types.UID]bool, len(s.Counting))
	for _, uid := range s.Counting {
		counted[uid] = true
	}
	s.Counting = nil
	var unmarked, fresh []*v1alpha1.Transcode
	for i := range all {
		t := &all[i]
		if _, marked := t.Annotations[v1alpha1.CountedAnnotation]; marked || t.Status.Phase != v1alpha1.PhaseSucceeded {
			continue
		}
		if counted[t.UID] {
			s.Counting = append(s.Counting, t.UID)
			unmarked = append(unmarked, t)
		} else {
			fresh = append(fresh, t)
		}
	}
	for _, t := range fresh[:min(len(fresh), max(0, maxCounting-len(s.Counting)))] {
		s.Counting = append(s.Counting, t.UID)
		unmarked = append(unmarked, t)
		// A resumed run does not say which of the two it was, but only a file
		// that was moved has the same size.
		if t.Status.OutputBytes == t.Spec.SourceBytes {
			s.MovedFiles++
			continue
		}
		s.ConvertedFiles++
		if t.Status.OutputBytes > 0 { // else the result could not be read
			s.SourceBytes += t.Spec.SourceBytes
			s.OutputBytes += t.Status.OutputBytes
		}
	}
	slices.Sort(s.Counting) // the cache has no order
	s.Saved = savedText(s.SourceBytes, s.OutputBytes)
	return s, unmarked
}

// savedText uses decimal units, as on the label of a disk.
func savedText(source, output int64) string {
	if source == 0 {
		return ""
	}
	saved := float64(source - output)
	unit, divisor := "MB", 1e6
	switch abs := math.Abs(saved); {
	case abs >= 1e12:
		unit, divisor = "TB", 1e12
	case abs >= 1e9:
		unit, divisor = "GB", 1e9
	}
	if saved < 0 {
		return fmt.Sprintf("%.1f %s (%s)", saved/divisor, unit, convert.SizeChange(source, output))
	}
	return fmt.Sprintf("%.1f %s (%.0f%%)", saved/divisor, unit, 100*saved/float64(source))
}
