package controller

import (
	"cmp"
	"sync/atomic"

	"github.com/prometheus/client_golang/prometheus"
	"sigs.k8s.io/controller-runtime/pkg/metrics"

	"github.com/Toastyice/ffkube/api/v1alpha1"
)

var (
	queueSize = &queueMetric{desc: prometheus.NewDesc(
		"ffkube_transcodes", "Transcodes by library and phase.", []string{"library", "phase"}, nil)}
	finished = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "ffkube_transcodes_finished_total", Help: "Finished transcodes by library and phase.",
	}, []string{"library", "phase"})
	savedBytes = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "ffkube_saved_bytes_total", Help: "Bytes saved by successful transcodes.",
	}, []string{"library"})
	// Frames divided by seconds is the speed of a worker. The label is not "node",
	// because scraping often sets that to the node of the operator.
	encodedFrames = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "ffkube_transcode_frames_total", Help: "Video frames encoded by successful transcodes.",
	}, []string{"library", "worker"})
	encodedSeconds = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "ffkube_transcode_seconds_total",
		Help: "Run time of successful transcodes that encoded video, including checks and copying.",
	}, []string{"library", "worker"})
	// These come from the status of the library, so they survive a restart.
	libraryFiles = prometheus.NewGaugeVec(prometheus.GaugeOpts{
		Name: "ffkube_library_files", Help: "Successful files since the library was created, converted or moved unchanged.",
	}, []string{"library", "action"})
	librarySourceBytes = prometheus.NewGaugeVec(prometheus.GaugeOpts{
		Name: "ffkube_library_source_bytes", Help: "Size of all converted files before the conversion.",
	}, []string{"library"})
	libraryOutputBytes = prometheus.NewGaugeVec(prometheus.GaugeOpts{
		Name: "ffkube_library_output_bytes", Help: "Size of all converted files after the conversion.",
	}, []string{"library"})
)

func init() {
	metrics.Registry.MustRegister(libraryFiles, librarySourceBytes, libraryOutputBytes, queueSize, finished, savedBytes, encodedFrames, encodedSeconds)
}

func observeLibrary(name string, s *v1alpha1.LibraryStatistics) {
	libraryFiles.WithLabelValues(name, "converted").Set(float64(s.ConvertedFiles))
	libraryFiles.WithLabelValues(name, "moved").Set(float64(s.MovedFiles))
	librarySourceBytes.WithLabelValues(name).Set(float64(s.SourceBytes))
	libraryOutputBytes.WithLabelValues(name).Set(float64(s.OutputBytes))
}

func forgetLibrary(name string) {
	for _, m := range []*prometheus.GaugeVec{libraryFiles, librarySourceBytes, libraryOutputBytes} {
		m.DeletePartialMatch(prometheus.Labels{"library": name})
	}
}

// queueMetric replaces all its numbers at once. An ordinary gauge would be empty or
// half counted for a moment at each update, and an alert could end because of that.
type queueMetric struct {
	desc *prometheus.Desc
	now  atomic.Pointer[map[libraryPhase]int]
}

type libraryPhase struct {
	library string
	phase   v1alpha1.Phase
}

func (q *queueMetric) Describe(ch chan<- *prometheus.Desc) { ch <- q.desc }

func (q *queueMetric) Collect(ch chan<- prometheus.Metric) {
	now := q.now.Load()
	if now == nil {
		return // not counted yet
	}
	for k, n := range *now {
		ch <- prometheus.MustNewConstMetric(q.desc, prometheus.GaugeValue, float64(n), k.library, string(k.phase))
	}
}

func (q *queueMetric) observe(all []v1alpha1.Transcode) {
	now := map[libraryPhase]int{}
	for _, t := range all {
		now[libraryPhase{t.Spec.Library, cmp.Or(t.Status.Phase, v1alpha1.PhasePending)}]++
	}
	q.now.Store(&now)
}

func observeFinished(t *v1alpha1.Transcode) {
	finished.WithLabelValues(t.Spec.Library, string(t.Status.Phase)).Inc()
	if saved := t.Spec.SourceBytes - t.Status.OutputBytes; t.Status.OutputBytes > 0 && saved > 0 {
		savedBytes.WithLabelValues(t.Spec.Library).Add(float64(saved))
	}
	if t.Status.Frames > 0 && t.Status.Duration != nil {
		encodedFrames.WithLabelValues(t.Spec.Library, t.Status.Node).Add(float64(t.Status.Frames))
		encodedSeconds.WithLabelValues(t.Spec.Library, t.Status.Node).Add(t.Status.Duration.Seconds())
	}
}
