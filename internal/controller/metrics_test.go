package controller

import (
	"sync"
	"testing"

	"github.com/prometheus/client_golang/prometheus"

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
