package controller

import (
	"testing"
	"time"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"github.com/Toastyice/ffkube/api/v1alpha1"
)

// A Job may have the name of a Transcode but belong to something else. The operator must
// not delete it, and must not take its success for that of the conversion.
func TestForeignJobIsLeftAlone(t *testing.T) {
	entry := func(tr *v1alpha1.Transcode, change func(*v1alpha1.Transcode)) *v1alpha1.Transcode {
		change(tr)
		return tr
	}
	for _, tc := range []struct {
		name  string
		entry *v1alpha1.Transcode
	}{
		{"waiting", waitingEntry()},
		{"suspended", entry(waitingEntry(), func(tr *v1alpha1.Transcode) { tr.Spec.Suspend = true })},
		{"retry", entry(finishedEntry(v1alpha1.PhaseFailed, day), func(tr *v1alpha1.Transcode) {
			tr.Annotations = map[string]string{v1alpha1.RetryAnnotation: ""}
		})},
		{"expired", finishedEntry(v1alpha1.PhaseSucceeded, 8*day)},
		{"deleted", entry(waitingEntry(), func(tr *v1alpha1.Transcode) {
			tr.DeletionTimestamp, tr.Finalizers = new(metav1.Now()), []string{v1alpha1.JobFinalizer}
		})},
	} {
		for _, owner := range []string{"nobody", "an older Transcode of that name"} {
			for _, complete := range []bool{false, true} {
				job := jobOf(t, tc.entry)
				if owner == "nobody" {
					job.OwnerReferences = nil
				} else {
					job.OwnerReferences[0].UID = "older"
				}
				if complete {
					job.Status.Conditions = []batchv1.JobCondition{{Type: batchv1.JobComplete, Status: corev1.ConditionTrue, LastTransitionTime: metav1.NewTime(time.Now())}}
				}
				c := fakeServer(t, interceptor.Funcs{}, tc.entry.DeepCopy(), job)
				key := client.ObjectKeyFromObject(tc.entry)
				read := func() (tr v1alpha1.Transcode, job batchv1.Job) {
					t.Helper()
					if err := c.Get(t.Context(), key, &tr); err != nil {
						t.Errorf("%s, Job of %s, complete %v: Transcode: %v", tc.name, owner, complete, err)
					}
					if err := c.Get(t.Context(), key, &job); err != nil {
						t.Errorf("%s, Job of %s, complete %v: Job: %v", tc.name, owner, complete, err)
					}
					return tr, job
				}
				trBefore, jobBefore := read()
				r := &TranscodeReconciler{Client: c, Live: c, Options: &Options{KeepSucceeded: 7 * day}, Refused: &refusals{}}
				if _, err := r.Reconcile(t.Context(), ctrl.Request{NamespacedName: key}); err == nil {
					t.Errorf("%s, Job of %s, complete %v: no error", tc.name, owner, complete)
				}
				trAfter, jobAfter := read()
				if !equality.Semantic.DeepEqual(trBefore, trAfter) || !equality.Semantic.DeepEqual(jobBefore, jobAfter) {
					t.Errorf("%s, Job of %s, complete %v: something was changed", tc.name, owner, complete)
				}
			}
		}
	}
}
