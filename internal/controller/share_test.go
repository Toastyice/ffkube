package controller

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"github.com/Toastyice/ffkube/api/v1alpha1"
)

func TestScanOfHungShare(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var s shareScan
		answers := make(chan struct{})
		stuck := func(ctx context.Context, step func()) (*scanned, error) {
			step()
			<-answers // like a call to NFS: it does not care about ctx
			return nil, ctx.Err()
		}
		began := time.Now()
		if _, err := s.run(t.Context(), stuck); !errors.Is(err, errShareSilent) {
			t.Fatal(err)
		}
		if took := time.Since(began); took > 2*shareTimeout {
			t.Errorf("noticed after %s", took)
		}

		// Another library must neither wait as long again nor add one more stuck scan.
		began = time.Now()
		_, err := s.run(t.Context(), func(context.Context, func()) (*scanned, error) {
			t.Error("a second scan was started")
			return nil, nil
		})
		if !errors.Is(err, errShareSilent) || time.Since(began) != 0 {
			t.Errorf("%v after %s", err, time.Since(began))
		}

		close(answers)
		synctest.Wait()
		// Slow, but it moves on: 100 folders, one every 50 seconds.
		got, err := s.run(t.Context(), func(_ context.Context, step func()) (*scanned, error) {
			for range 100 {
				time.Sleep(50 * time.Second)
				step()
			}
			return &scanned{young: 7}, nil
		})
		if err != nil || got.young != 7 {
			t.Errorf("%+v, %v", got, err)
		}
	})
}

func TestLibraryOnHungShare(t *testing.T) {
	q, _ := queueWith(t, nil) // for its libraries
	r := &LibraryReconciler{Client: q.Client, Options: &Options{Namespace: "n", MediaRoot: t.TempDir(), MoreClaims: []string{"nas2"}, ClaimsRoot: t.TempDir()}}
	hung := make(chan struct{})
	r.shares = map[string]*shareScan{"": {hung: hung}}
	key := client.ObjectKey{Namespace: "n", Name: "a"}
	ready := func() *metav1.Condition {
		t.Helper()
		if _, err := r.Reconcile(t.Context(), ctrl.Request{NamespacedName: key}); err != nil {
			t.Fatal(err)
		}
		var lib v1alpha1.MediaLibrary
		if err := q.Get(t.Context(), key, &lib); err != nil {
			t.Fatal(err)
		}
		return meta.FindStatusCondition(lib.Status.Conditions, v1alpha1.ConditionReady)
	}
	if c := ready(); c == nil || c.Status != metav1.ConditionFalse || c.Reason != "ShareNotAnswering" {
		t.Errorf("%+v", c)
	}
	moveTo := func(claim string) {
		t.Helper()
		var lib v1alpha1.MediaLibrary
		if err := q.Get(t.Context(), key, &lib); err != nil {
			t.Fatal(err)
		}
		lib.Spec.Claim = claim
		if err := q.Update(t.Context(), &lib); err != nil {
			t.Fatal(err)
		}
	}
	moveTo("nas2")
	if c := ready(); c == nil || c.Reason != "ScanFailed" {
		t.Errorf("held up by another share: %+v", c)
	}
	moveTo("")
	close(hung)
	if c := ready(); c == nil || c.Reason != "ScanFailed" { // the folder is missing, so it was really read
		t.Errorf("%+v", c)
	}
}

type silentShare struct{}

func (silentShare) RoundTrip(*http.Request) (*http.Response, error) {
	return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"stage":"Encoding","percent":42,"shareSilent":true}`))}, nil
}

func TestConversionOnHungShareSaysSo(t *testing.T) {
	tr := waitingEntry()
	job := jobOf(t, tr)
	pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "a-1", Namespace: "n", Labels: map[string]string{batchv1.JobNameLabel: "a"}},
		Spec: corev1.PodSpec{NodeName: "worker"}, Status: corev1.PodStatus{Phase: corev1.PodRunning, PodIP: "10.0.0.1"}}
	c := fakeServer(t, interceptor.Funcs{}, tr, job, pod)
	r := &TranscodeReconciler{Client: c, Live: c, Refused: &refusals{}, Options: &Options{HTTP: &http.Client{Transport: silentShare{}}}}
	key := client.ObjectKeyFromObject(tr)
	if _, err := r.Reconcile(t.Context(), ctrl.Request{NamespacedName: key}); err != nil {
		t.Fatal(err)
	}
	if err := c.Get(t.Context(), key, tr); err != nil {
		t.Fatal(err)
	}
	if s := tr.Status; s.Phase != v1alpha1.PhaseRunning || s.ProgressPercent != 42 || !strings.Contains(s.Message, "share does not answer") {
		t.Errorf("%+v", s)
	}
}
