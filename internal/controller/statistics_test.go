package controller

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/Toastyice/ffkube/api/v1alpha1"
)

func countable(name string, phase v1alpha1.Phase, source, output int64) *v1alpha1.Transcode {
	return &v1alpha1.Transcode{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "n", UID: types.UID("uid-" + name), Labels: map[string]string{labelLibrary: "lib"}},
		Spec:       v1alpha1.TranscodeSpec{Library: "lib", Source: name + ".mkv", SourceBytes: source},
		Status:     v1alpha1.TranscodeStatus{Phase: phase, OutputBytes: output},
	}
}

// Each file counts once, wherever the operator stops.
func TestStatisticsCountOnce(t *testing.T) {
	stop := errors.New("stopped")
	for _, failAt := range []int{0, 1, 2, 3, 4} { // write request that fails, 0 for none
		t.Run(fmt.Sprint(failAt), func(t *testing.T) {
			lib := &v1alpha1.MediaLibrary{ObjectMeta: metav1.ObjectMeta{Name: "lib", Namespace: "n"}}
			other := countable("other", v1alpha1.PhaseSucceeded, 999, 1)
			other.Labels[labelLibrary] = "another"
			writes := 0
			fail := func() error {
				if writes++; writes == failAt {
					return stop
				}
				return nil
			}
			c := fakeServer(t, interceptor.Funcs{
				Patch: func(ctx context.Context, w client.WithWatch, o client.Object, p client.Patch, opts ...client.PatchOption) error {
					if err := fail(); err != nil {
						return err
					}
					return w.Patch(ctx, o, p, opts...)
				},
				SubResourcePatch: func(ctx context.Context, w client.Client, sub string, o client.Object, p client.Patch, opts ...client.SubResourcePatchOption) error {
					if err := fail(); err != nil {
						return err
					}
					return w.SubResource(sub).Patch(ctx, o, p, opts...)
				},
			}, lib, other,
				countable("a", v1alpha1.PhaseSucceeded, 5e9, 2e9),
				countable("larger", v1alpha1.PhaseSucceeded, 1e9, 2e9),
				countable("moved", v1alpha1.PhaseSucceeded, 7e9, 7e9),
				countable("unread", v1alpha1.PhaseSucceeded, 7e9, 0),
				countable("failed", v1alpha1.PhaseFailed, 7e9, 0),
				countable("reported", v1alpha1.PhaseReported, 7e9, 0),
				countable("running", v1alpha1.PhaseRunning, 7e9, 0))
			r := &LibraryReconciler{Client: c}
			failed := 0
			for range 4 {
				var now v1alpha1.MediaLibrary
				if err := c.Get(t.Context(), client.ObjectKeyFromObject(lib), &now); err != nil {
					t.Fatal(err)
				}
				if err := r.count(t.Context(), &now); errors.Is(err, stop) {
					failed++
				} else if err != nil {
					t.Fatal(err)
				}
			}
			if want := min(failAt, 1); failed != want {
				t.Fatalf("stopped %d times, want %d", failed, want)
			}
			if err := c.Get(t.Context(), client.ObjectKeyFromObject(lib), lib); err != nil {
				t.Fatal(err)
			}
			s := lib.Status.Statistics
			if s.ConvertedFiles != 3 || s.MovedFiles != 1 || s.SourceBytes != 6e9 || s.OutputBytes != 4e9 || s.Saved != "2.0 GB (33%)" || len(s.Counting) != 0 {
				t.Errorf("%+v", s)
			}
		})
	}
}

// A stale copy of the library would bring back old totals.
func TestStatisticsFromStaleLibrary(t *testing.T) {
	c := fakeServer(t, interceptor.Funcs{}, &v1alpha1.MediaLibrary{ObjectMeta: metav1.ObjectMeta{Name: "lib", Namespace: "n"}},
		countable("a", v1alpha1.PhaseSucceeded, 5e9, 2e9))
	key := types.NamespacedName{Namespace: "n", Name: "lib"}
	var stale, now v1alpha1.MediaLibrary
	if err := c.Get(t.Context(), key, &stale); err != nil {
		t.Fatal(err)
	}
	stale.DeepCopyInto(&now)
	r := &LibraryReconciler{Client: c}
	if err := r.count(t.Context(), &now); err != nil {
		t.Fatal(err)
	}
	if err := c.Create(t.Context(), countable("b", v1alpha1.PhaseSucceeded, 5e9, 2e9)); err != nil {
		t.Fatal(err)
	}
	if err := r.count(t.Context(), &stale); !apierrors.IsConflict(err) {
		t.Errorf("got %v, want a conflict", err)
	}
}

func TestStatisticsLimit(t *testing.T) {
	var all []v1alpha1.Transcode
	for i := range maxCounting + 5 {
		all = append(all, *countable(fmt.Sprint(i), v1alpha1.PhaseSucceeded, 3e6, 1e6))
	}
	s, unmarked := addFinished(v1alpha1.LibraryStatistics{}, all)
	if s.ConvertedFiles != maxCounting || len(s.Counting) != maxCounting || len(unmarked) != maxCounting {
		t.Errorf("%d files, %d in the list, %d to mark", s.ConvertedFiles, len(s.Counting), len(unmarked))
	}
	for _, u := range unmarked {
		u.Annotations = map[string]string{v1alpha1.CountedAnnotation: "true"}
	}
	if s, _ = addFinished(s, all); s.ConvertedFiles != maxCounting+5 || len(s.Counting) != 5 {
		t.Errorf("%d files, %d in the list", s.ConvertedFiles, len(s.Counting))
	}
}

func TestSavedText(t *testing.T) {
	for _, tc := range []struct {
		source, output int64
		want           string
	}{
		{0, 0, ""},
		{100e6, 40e6, "60.0 MB (60%)"},
		{5e12, 38e11, "1.2 TB (24%)"},
		{100e9, 112e9, "-12.0 GB (12% larger)"},
		{2e9, 5e9, "-3.0 GB (2.5 times larger)"},
	} {
		if got := savedText(tc.source, tc.output); got != tc.want {
			t.Errorf("%d %d: got %q, want %q", tc.source, tc.output, got, tc.want)
		}
	}
}

func TestUncountedEntryStays(t *testing.T) {
	tr := finishedEntry(v1alpha1.PhaseSucceeded, 99*day)
	delete(tr.Annotations, v1alpha1.CountedAnnotation)
	c := fakeServer(t, interceptor.Funcs{}, tr)
	r := &TranscodeReconciler{Client: c, Live: c, Options: &Options{KeepSucceeded: time.Hour}, Refused: &refusals{}}
	key := client.ObjectKeyFromObject(tr)
	if _, err := r.Reconcile(t.Context(), ctrl.Request{NamespacedName: key}); err != nil {
		t.Fatal(err)
	}
	if err := c.Get(t.Context(), key, tr); err != nil {
		t.Errorf("removed before it was counted: %v", err)
	}
}
