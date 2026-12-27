package controller

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/yaml"

	"github.com/Toastyice/ffkube/api/v1alpha1"
)

// These tests use one fake client as the cache and another one as the API server,
// so that the two can disagree.

var errAsked = errors.New("the API server was asked")

func fakeServer(t *testing.T, funcs interceptor.Funcs, objects ...client.Object) client.Client {
	t.Helper()
	scheme := runtime.NewScheme()
	for _, add := range []func(*runtime.Scheme) error{v1alpha1.AddToScheme, clientgoscheme.AddToScheme} {
		if err := add(scheme); err != nil {
			t.Fatal(err)
		}
	}
	return fake.NewClientBuilder().WithScheme(scheme).WithObjects(objects...).WithStatusSubresource(&v1alpha1.Transcode{}, &v1alpha1.MediaLibrary{}, &v1alpha1.FFmpegJob{}).WithInterceptorFuncs(funcs).Build()
}

func waitingEntry() *v1alpha1.Transcode {
	return &v1alpha1.Transcode{
		ObjectMeta: metav1.ObjectMeta{Name: "a", Namespace: "n", UID: "1"},
		Spec:       v1alpha1.TranscodeSpec{Library: "lib", Source: "x.mkv"},
		Status:     v1alpha1.TranscodeStatus{Phase: v1alpha1.PhasePending, File: "x.mkv"},
	}
}

func finishedEntry(phase v1alpha1.Phase, ago time.Duration) *v1alpha1.Transcode {
	tr := waitingEntry()
	tr.Status.Phase = phase
	tr.Annotations = map[string]string{v1alpha1.CountedAnnotation: "true"}
	tr.Status.CompletionTime = new(metav1.NewTime(time.Now().Add(-ago)))
	return tr
}

func jobOf(t *testing.T, tr *v1alpha1.Transcode) *batchv1.Job {
	t.Helper()
	job := &batchv1.Job{ObjectMeta: metav1.ObjectMeta{Name: tr.Name, Namespace: tr.Namespace, Labels: encoderLabels()}}
	scheme := runtime.NewScheme()
	if err := v1alpha1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	if err := controllerutil.SetControllerReference(tr, job, scheme); err != nil {
		t.Fatal(err)
	}
	return job
}

const day = 24 * time.Hour

// With thousands of entries, even one request a minute for each is too much.
func TestIdleEntriesAskNothing(t *testing.T) {
	change := func(tr *v1alpha1.Transcode, f func(*v1alpha1.Transcode)) *v1alpha1.Transcode { f(tr); return tr }
	for _, tc := range []struct {
		name  string
		entry *v1alpha1.Transcode
		job   bool
		asks  bool
		again time.Duration
	}{
		{"waiting", waitingEntry(), false, false, time.Minute},
		{"succeeded", finishedEntry(v1alpha1.PhaseSucceeded, 2*day), false, false, 5 * day},
		{"succeeded, with Job", finishedEntry(v1alpha1.PhaseSucceeded, 0), true, false, time.Hour},
		{"reported", finishedEntry(v1alpha1.PhaseReported, 99*day), false, false, 0},
		{"failed, with Job", finishedEntry(v1alpha1.PhaseFailed, 99*day), true, false, 0},

		{"waiting, with Job", waitingEntry(), true, true, 0},
		{"new", change(waitingEntry(), func(tr *v1alpha1.Transcode) { tr.Status = v1alpha1.TranscodeStatus{} }), false, true, 0},
		{"new reason to wait", change(waitingEntry(), func(tr *v1alpha1.Transcode) { tr.Status.Message = "no longer true" }), false, true, 0},
		{"suspended by the user", change(waitingEntry(), func(tr *v1alpha1.Transcode) { tr.Spec.Suspend = true }), false, true, 0},
		{"retry", change(finishedEntry(v1alpha1.PhaseFailed, day), func(tr *v1alpha1.Transcode) {
			tr.Annotations = map[string]string{v1alpha1.RetryAnnotation: ""}
		}), true, true, 0},
		{"deleted", change(waitingEntry(), func(tr *v1alpha1.Transcode) {
			tr.DeletionTimestamp, tr.Finalizers = new(metav1.Now()), []string{v1alpha1.JobFinalizer}
		}), false, true, 0},
		{"Job expired", finishedEntry(v1alpha1.PhaseReported, 2*time.Hour), true, true, 0},
		{"entry expired", finishedEntry(v1alpha1.PhaseSucceeded, 8*day), false, true, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			node := &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "worker"}, Status: corev1.NodeStatus{Allocatable: large}}
			objects := []client.Object{tc.entry, node}
			if tc.job {
				objects = append(objects, jobOf(t, tc.entry))
			}
			live := fakeServer(t, interceptor.Funcs{
				Get: func(context.Context, client.WithWatch, client.ObjectKey, client.Object, ...client.GetOption) error {
					return errAsked
				},
			})
			r := &TranscodeReconciler{Client: fakeServer(t, interceptor.Funcs{}, objects...), Live: live, Options: &Options{KeepSucceeded: 7 * day}, Refused: &refusals{}}
			got, err := r.Reconcile(t.Context(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(tc.entry)})
			if asked := errors.Is(err, errAsked); asked != tc.asks || err != nil && !asked {
				t.Fatalf("asked %v, want %v, error %v", asked, tc.asks, err)
			}
			if d := tc.again - got.RequeueAfter; d < 0 || d > time.Minute && tc.again != 0 {
				t.Errorf("looks again after %s, want %s", got.RequeueAfter, tc.again)
			}
		})
	}
}

var large = corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("99"), corev1.ResourceMemory: resource.MustParse("99Gi"),
	corev1.ResourceEphemeralStorage: resource.MustParse("9Ti")}

func TestFinishedJobsAreRemoved(t *testing.T) {
	for _, tc := range []struct {
		phase            v1alpha1.Phase
		ago              time.Duration
		hasJob           bool
		wantJob, wantRow bool
	}{
		{v1alpha1.PhaseSucceeded, 50 * time.Minute, true, true, true},
		{v1alpha1.PhaseSucceeded, 70 * time.Minute, true, false, true},
		{v1alpha1.PhaseSucceeded, 8 * day, true, false, true}, // the entry follows when the Job is gone
		{v1alpha1.PhaseSucceeded, 8 * day, false, false, false},
		{v1alpha1.PhaseReported, 70 * time.Minute, true, false, true},
		{v1alpha1.PhaseReported, 99 * day, false, false, true},
		{v1alpha1.PhaseFailed, 99 * day, true, true, true}, // someone may still read the log
	} {
		tr := finishedEntry(tc.phase, tc.ago)
		objects := []client.Object{tr}
		if tc.hasJob {
			objects = append(objects, jobOf(t, tr))
		}
		c := fakeServer(t, interceptor.Funcs{}, objects...)
		key := client.ObjectKeyFromObject(tr)
		r := &TranscodeReconciler{Client: c, Live: c, Options: &Options{KeepSucceeded: 7 * day}, Refused: &refusals{}}
		if _, err := r.Reconcile(t.Context(), ctrl.Request{NamespacedName: key}); err != nil {
			t.Fatal(err)
		}
		exists := func(o client.Object) bool {
			err := c.Get(t.Context(), key, o)
			if client.IgnoreNotFound(err) != nil {
				t.Fatal(err)
			}
			return !apierrors.IsNotFound(err)
		}
		if job, row := exists(&batchv1.Job{}), exists(&v1alpha1.Transcode{}); job != tc.wantJob || row != tc.wantRow {
			t.Errorf("%s %s ago: Job %v, want %v; Transcode %v, want %v", tc.phase, tc.ago, job, tc.wantJob, row, tc.wantRow)
		}
	}
}

// The queue decides from the cache, but must not start what has changed since.
func TestQueueWithStaleCache(t *testing.T) {
	for name, change := range map[string]func(*v1alpha1.Transcode) *v1alpha1.Transcode{
		"unchanged": func(tr *v1alpha1.Transcode) *v1alpha1.Transcode { return tr },
		"suspended": func(tr *v1alpha1.Transcode) *v1alpha1.Transcode { tr.Spec.Suspend = true; return tr },
		"finished":  func(tr *v1alpha1.Transcode) *v1alpha1.Transcode { tr.Status.Phase = v1alpha1.PhaseSucceeded; return tr },
		"replaced":  func(tr *v1alpha1.Transcode) *v1alpha1.Transcode { tr.UID = "2"; return tr },
		"deleted": func(tr *v1alpha1.Transcode) *v1alpha1.Transcode {
			tr.DeletionTimestamp, tr.Finalizers = new(metav1.Now()), []string{v1alpha1.JobFinalizer}
			return tr
		},
		"gone": func(*v1alpha1.Transcode) *v1alpha1.Transcode { return nil },
	} {
		t.Run(name, func(t *testing.T) {
			node := &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "worker"}, Status: corev1.NodeStatus{
				Allocatable: large, Conditions: []corev1.NodeCondition{{Type: corev1.NodeReady, Status: corev1.ConditionTrue}}}}
			lib := &v1alpha1.MediaLibrary{ObjectMeta: metav1.ObjectMeta{Name: "lib", Namespace: "n"}, Spec: v1alpha1.MediaLibrarySpec{
				ProfileRef: v1alpha1.ProfileRef{Name: "p"}, InputPath: "in", OutputPath: "out", StagingPath: ".staging", Trash: v1alpha1.TrashSpec{Path: ".trash"}}}
			data, err := os.ReadFile("../../profiles/anime-h265.yaml")
			if err != nil {
				t.Fatal(err)
			}
			prof := &v1alpha1.TranscodeProfile{}
			if err := yaml.UnmarshalStrict(data, prof); err != nil {
				t.Fatal(err)
			}
			prof.Name, prof.Namespace = "p", "n"
			cache := fakeServer(t, interceptor.Funcs{}, waitingEntry(), node, lib, prof)
			var now []client.Object
			if tr := change(waitingEntry()); tr != nil {
				now = append(now, tr)
			}
			live := fakeServer(t, interceptor.Funcs{
				List: func(ctx context.Context, c client.WithWatch, l client.ObjectList, opts ...client.ListOption) error {
					if _, all := l.(*v1alpha1.TranscodeList); all {
						return errAsked // thousands of entries, for every event
					}
					return c.List(ctx, l, opts...)
				},
			}, now...)
			r := &QueueReconciler{Client: cache, Live: live, Options: &Options{Namespace: "n", Image: "converter"}, Refused: &refusals{}}
			if _, err := r.Reconcile(t.Context(), ctrl.Request{}); err != nil {
				t.Fatal(err)
			}
			var jobs batchv1.JobList
			if err := cache.List(t.Context(), &jobs); err != nil {
				t.Fatal(err)
			}
			if started := len(jobs.Items) == 1; started != (name == "unchanged") {
				t.Errorf("%d Jobs", len(jobs.Items))
			}
		})
	}
}

func TestCacheKeepsNoManagedFields(t *testing.T) {
	tr := waitingEntry()
	tr.ManagedFields = []metav1.ManagedFieldsEntry{{Manager: "ffkube"}}
	got, err := CacheOptions("n").DefaultTransform(tr)
	if err != nil || len(got.(*v1alpha1.Transcode).ManagedFields) != 0 {
		t.Errorf("%+v %v", got, err)
	}
}
