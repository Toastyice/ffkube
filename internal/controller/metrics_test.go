package controller

import (
	"sync"
	"testing"

	"github.com/prometheus/client_golang/prometheus"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/metrics"

	"github.com/Toastyice/ffkube/api/v1alpha1"
)

// Prometheus may ask at any moment. It must never see a queue that is only half counted.
func TestQueueMetricIsAlwaysComplete(t *testing.T) {
	all := make([]v1alpha1.Transcode, 2000)
	for i := range all {
		all[i].Spec.Library = "a"
	}
	q := &queueMetric{desc: queueSize.desc}
	q.observe(all)
	stop := make(chan struct{})
	var wg sync.WaitGroup
	wg.Go(func() {
		for {
			select {
			case <-stop:
				return
			default:
				q.observe(all)
			}
		}
	})
	defer wg.Wait()
	defer close(stop)
	r := prometheus.NewRegistry()
	r.MustRegister(q)
	for range 2000 {
		got, err := r.Gather()
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != 1 || len(got[0].Metric) != 1 || got[0].Metric[0].GetGauge().GetValue() != 2000 {
			t.Fatalf("got %v, want 2000 pending files", got)
		}
	}
}

// Otherwise a dashboard shows the space saved by a deleted library until the operator restarts.
func TestDeletedLibraryHasNoMetrics(t *testing.T) {
	library := func(name string) *v1alpha1.MediaLibrary {
		return &v1alpha1.MediaLibrary{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "n"}, Spec: v1alpha1.MediaLibrarySpec{Suspend: true}}
	}
	deleted, stays := library("metrics-deleted"), library("metrics-stays")
	c := fakeServer(t, interceptor.Funcs{}, deleted, stays)
	r := &LibraryReconciler{Client: c, Options: &Options{}}
	reconcile := func(lib *v1alpha1.MediaLibrary) {
		t.Helper()
		if _, err := r.Reconcile(t.Context(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(lib)}); err != nil {
			t.Fatal(err)
		}
	}
	// What Prometheus gets.
	check := func(lib *v1alpha1.MediaLibrary, want int) {
		t.Helper()
		all, err := metrics.Registry.Gather()
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, family := range all {
			for _, m := range family.Metric {
				for _, l := range m.Label {
					if l.GetName() == "library" && l.GetValue() == lib.Name {
						got = append(got, family.GetName())
					}
				}
			}
		}
		if len(got) != want {
			t.Errorf("%s has the metrics %v, want %d", lib.Name, got, want)
		}
	}
	reconcile(deleted)
	reconcile(stays)
	check(deleted, 4) // converted files, moved files, size before and after
	check(stays, 4)
	if err := c.Delete(t.Context(), deleted); err != nil {
		t.Fatal(err)
	}
	reconcile(deleted)
	check(deleted, 0)
	check(stays, 4)
}
