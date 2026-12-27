package controller

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	admissionv1 "k8s.io/api/admissionregistration/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/yaml"

	"github.com/Toastyice/ffkube/api/v1alpha1"
)

var errQuota = apierrors.NewForbidden(schema.GroupResource{Group: "batch", Resource: "jobs"}, "a-bad", errors.New("exceeded quota"))

// queueWith has two workers, and the library a with the files bad and good, and b
// with other. Creating the Job of bad gives the error.
func queueWith(t *testing.T, refuse error) (q *QueueReconciler, tries *int) {
	t.Helper()
	data, err := os.ReadFile("../../profiles/anime-h265.yaml")
	if err != nil {
		t.Fatal(err)
	}
	prof := &v1alpha1.TranscodeProfile{}
	if err := yaml.UnmarshalStrict(data, prof); err != nil {
		t.Fatal(err)
	}
	prof.Name, prof.Namespace = "p", "n"
	objects := []client.Object{prof}
	for _, name := range []string{"worker1", "worker2"} {
		objects = append(objects, &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: name}, Status: corev1.NodeStatus{
			Allocatable: large, Conditions: []corev1.NodeCondition{{Type: corev1.NodeReady, Status: corev1.ConditionTrue}}}})
	}
	for i, lib := range []string{"b", "a"} { // a goes first
		objects = append(objects, &v1alpha1.MediaLibrary{ObjectMeta: metav1.ObjectMeta{Name: lib, Namespace: "n"}, Spec: v1alpha1.MediaLibrarySpec{
			ProfileRef: v1alpha1.ProfileRef{Name: "p"}, Priority: int32(i), InputPath: lib + "/in", OutputPath: lib + "/out",
			StagingPath: lib + "/.staging", Trash: v1alpha1.TrashSpec{Path: lib + "/.trash"}}})
	}
	for _, name := range []string{"a-bad", "a-good", "b-other"} {
		tr := waitingEntry()
		tr.Name, tr.UID = name, types.UID(name)
		tr.Spec.Library, tr.Spec.Source, _ = strings.Cut(name, "-")
		objects = append(objects, tr)
	}
	tries = new(0)
	c := fakeServer(t, interceptor.Funcs{
		Create: func(ctx context.Context, c client.WithWatch, o client.Object, opts ...client.CreateOption) error {
			if o.GetName() == "a-bad" {
				*tries++
				return refuse
			}
			return c.Create(ctx, o, opts...)
		},
	}, objects...)
	return &QueueReconciler{Client: c, Live: c, Options: &Options{Namespace: "n", Image: "converter"}, Refused: &refusals{}}, tries
}

func jobNames(t *testing.T, c client.Client) string {
	t.Helper()
	var jobs batchv1.JobList
	if err := c.List(t.Context(), &jobs); err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, j := range jobs.Items {
		names = append(names, j.Name)
	}
	return strings.Join(names, " ")
}

func TestRefusedJobDoesNotStopTheQueue(t *testing.T) {
	q, tries := queueWith(t, errQuota)

	// Not more than one refusal for each library, or a quota would lead to
	// thousands of requests.
	for i, want := range []string{"b-other", "a-good b-other"} {
		got, err := q.Reconcile(t.Context(), ctrl.Request{})
		if err != nil {
			t.Fatal(err)
		}
		if names := jobNames(t, q.Client); names != want {
			t.Errorf("pass %d: Jobs %q, want %q", i+1, names, want)
		}
		if i == 0 && got.RequeueAfter != refusedInterval {
			t.Errorf("the next file is tried after %s", got.RequeueAfter)
		}
	}
	if *tries != 1 {
		t.Errorf("the refused file was tried %d times", *tries)
	}

	r := &TranscodeReconciler{Client: q.Client, Live: q.Live, Options: q.Options, Refused: q.Refused}
	key := client.ObjectKey{Namespace: "n", Name: "a-bad"}
	if _, err := r.Reconcile(t.Context(), ctrl.Request{NamespacedName: key}); err != nil {
		t.Fatal(err)
	}
	var bad v1alpha1.Transcode
	if err := q.Get(t.Context(), key, &bad); err != nil {
		t.Fatal(err)
	}
	if bad.Status.Phase != v1alpha1.PhasePending || !strings.Contains(bad.Status.Message, "exceeded quota") {
		t.Errorf("status %+v", bad.Status)
	}
}

// A problem of the API server is not one of the file. It is tried again soon.
func TestAPIProblemIsNotARefusal(t *testing.T) {
	gr := schema.GroupResource{Group: "batch", Resource: "jobs"}
	for _, problem := range []error{
		apierrors.NewServiceUnavailable("starting"), apierrors.NewTooManyRequests("busy", 1),
		apierrors.NewConflict(gr, "a-bad", errors.New("quota changed")), context.DeadlineExceeded,
	} {
		q, _ := queueWith(t, problem)
		if _, err := q.Reconcile(t.Context(), ctrl.Request{}); !errors.Is(err, problem) {
			t.Errorf("%v: got %v", problem, err)
		}
		if m := q.Refused.reason("a-bad"); m != "" {
			t.Errorf("%v: noted as %q", problem, m)
		}
	}
}

func TestMaxConversions(t *testing.T) {
	job := func(name, library string, change func(*batchv1.Job)) *batchv1.Job {
		j := &batchv1.Job{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "n", Labels: encoderLabels()}}
		if library != "" {
			j.Labels[labelLibrary] = library
		}
		if change != nil {
			change(j)
		}
		return j
	}
	finished := func(j *batchv1.Job) {
		j.Status.Conditions = []batchv1.JobCondition{{Type: batchv1.JobComplete, Status: corev1.ConditionTrue}}
	}
	report := func(j *batchv1.Job) { j.Labels[labelMode] = string(v1alpha1.ModeReport) }
	for _, tc := range []struct {
		name  string
		limit int32
		mode  v1alpha1.LibraryMode
		jobs  []*batchv1.Job
		want  string // what starts; the library a goes first
	}{
		{"no limit", 0, "", nil, "a-1 a-2 a-3 b-1"},
		{"one", 1, "", nil, "a-1 b-1"},
		{"two", 2, "", nil, "a-1 a-2 b-1"},
		{"one is running", 2, "", []*batchv1.Job{job("x", "a", nil)}, "a-1 b-1"},
		{"more are running than now allowed", 1, "", []*batchv1.Job{job("x", "a", nil), job("y", "a", nil)}, "b-1"},
		{"finished ones do not count", 1, "", []*batchv1.Job{job("x", "a", finished)}, "a-1 b-1"},
		{"reports do not count", 1, "", []*batchv1.Job{job("x", "a", report)}, "a-1 b-1"},
		{"other libraries do not count", 1, "", []*batchv1.Job{job("x", "b", nil), job("y", "", nil)}, "a-1 b-1"},
		{"reports are not limited", 1, v1alpha1.ModeReport, []*batchv1.Job{job("x", "a", nil)}, "a-1 a-2 a-3 b-1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			q, _ := queueWith(t, nil)
			change := func(name string, f func(*v1alpha1.MediaLibrary)) {
				lib := &v1alpha1.MediaLibrary{}
				if err := q.Get(t.Context(), client.ObjectKey{Namespace: "n", Name: name}, lib); err != nil {
					t.Fatal(err)
				}
				f(lib)
				if err := q.Update(t.Context(), lib); err != nil {
					t.Fatal(err)
				}
			}
			change("a", func(l *v1alpha1.MediaLibrary) { l.Spec.MaxConversions, l.Spec.Mode = tc.limit, tc.mode })
			var before []string
			create := func(o client.Object) {
				t.Helper()
				if err := q.Create(t.Context(), o); err != nil {
					t.Fatal(err)
				}
			}
			for _, name := range []string{"a-bad", "a-good", "b-other"} {
				if err := q.Delete(t.Context(), &v1alpha1.Transcode{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "n"}}); err != nil {
					t.Fatal(err)
				}
			}
			for _, name := range []string{"a-1", "a-2", "a-3", "b-1"} {
				tr := waitingEntry()
				tr.Name, tr.UID = name, types.UID(name)
				tr.Spec.Library, tr.Spec.Source, _ = strings.Cut(name, "-")
				create(tr)
			}
			for i := range 6 { // more than enough
				create(&corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: fmt.Sprintf("more%d", i)}, Status: corev1.NodeStatus{
					Allocatable: large, Conditions: []corev1.NodeCondition{{Type: corev1.NodeReady, Status: corev1.ConditionTrue}}}})
			}
			for _, j := range tc.jobs {
				before = append(before, j.Name)
				create(j.DeepCopy())
			}
			for range 2 { // the second pass must not start more
				if _, err := q.Reconcile(t.Context(), ctrl.Request{}); err != nil {
					t.Fatal(err)
				}
			}
			started := slices.DeleteFunc(strings.Fields(jobNames(t, q.Client)), func(n string) bool { return slices.Contains(before, n) })
			if got := strings.Join(started, " "); got != tc.want {
				t.Errorf("started %q, want %q", got, tc.want)
			}
		})
	}
}

func TestRefusals(t *testing.T) {
	now := time.Now()
	r := &refusals{}
	r.add("1", fmt.Errorf("%w: %w", errRefused, errQuota), now)
	if !r.paused("1", now.Add(refusedPause-time.Second)) || r.paused("1", now.Add(refusedPause)) || r.paused("2", now) {
		t.Error("wrong pause")
	}
	if r.reason("1") == "" { // stays until the next try has an outcome
		t.Error("no reason")
	}
	r.keep([]types.UID{"2"})
	if r.reason("1") != "" {
		t.Error("kept the reason of a file that no longer waits")
	}
}

// With a real refusal: the API server checks a policy of the administrator.
func TestJobRefusedByPolicy(t *testing.T) {
	t.Parallel()
	c := startCluster(t, "refused")
	name := "refused-" + c.ns
	policy := &admissionv1.ValidatingAdmissionPolicy{ObjectMeta: metav1.ObjectMeta{Name: name}, Spec: admissionv1.ValidatingAdmissionPolicySpec{
		MatchConstraints: &admissionv1.MatchResources{ResourceRules: []admissionv1.NamedRuleWithOperations{{RuleWithOperations: admissionv1.RuleWithOperations{
			Operations: []admissionv1.OperationType{admissionv1.Create},
			Rule:       admissionv1.Rule{APIGroups: []string{"batch"}, APIVersions: []string{"v1"}, Resources: []string{"jobs"}},
		}}}},
		Validations: []admissionv1.Validation{{Message: "not this one",
			Expression: "!object.spec.template.spec.containers[0].args.exists(a, a.endsWith('bad.mkv'))"}},
	}}
	binding := &admissionv1.ValidatingAdmissionPolicyBinding{ObjectMeta: metav1.ObjectMeta{Name: name}, Spec: admissionv1.ValidatingAdmissionPolicyBindingSpec{
		PolicyName: name, ValidationActions: []admissionv1.ValidationAction{admissionv1.Deny},
		MatchResources: &admissionv1.MatchResources{NamespaceSelector: &metav1.LabelSelector{MatchLabels: map[string]string{corev1.LabelMetadataName: c.ns}}},
	}}
	c.create(policy)
	c.create(binding)
	t.Cleanup(func() { _ = c.Delete(context.Background(), binding); _ = c.Delete(context.Background(), policy) })
	c.eventually("the policy works", func() (bool, string) {
		job := &batchv1.Job{ObjectMeta: metav1.ObjectMeta{Name: "probe", Namespace: c.ns}, Spec: batchv1.JobSpec{Template: corev1.PodTemplateSpec{
			Spec: corev1.PodSpec{RestartPolicy: corev1.RestartPolicyNever, Containers: []corev1.Container{{Name: "x", Image: "x", Args: []string{"bad.mkv"}}}}}}}
		err := c.Create(c.ctx, job, client.DryRunAll)
		return err != nil && strings.Contains(err.Error(), "not this one"), fmt.Sprint(err)
	})

	c.file("anime/in/bad.mkv", 2*time.Hour) // the oldest goes first
	c.file("anime/in/good.mkv", time.Hour)
	c.library("anime", 0)

	t.Log("the next file starts")
	c.pod("good.mkv")

	t.Log("the refused one says why it waits")
	bad := c.bySource()["bad.mkv"]
	patch := client.MergeFrom(bad.DeepCopy())
	bad.Annotations = map[string]string{"test": "look again"} // it would take up to a minute
	c.must(c.Patch(c.ctx, &bad, patch))
	c.eventually("an explanation", func() (bool, string) {
		s := c.bySource()["bad.mkv"].Status
		return s.Phase == v1alpha1.PhasePending && strings.Contains(s.Message, "not this one"), fmt.Sprintf("%+v", s)
	})
}
