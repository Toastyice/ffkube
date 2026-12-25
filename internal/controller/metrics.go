package controller

import (
	"github.com/prometheus/client_golang/prometheus"
	"sigs.k8s.io/controller-runtime/pkg/metrics"

	"github.com/Toastyice/ffkube/api/v1alpha1"
)

var (
	transcodes = prometheus.NewGaugeVec(prometheus.GaugeOpts{
		Name: "ffkube_transcodes", Help: "Transcodes by library and phase.",
	}, []string{"library", "phase"})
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
	metrics.Registry.MustRegister(libraryFiles, librarySourceBytes, libraryOutputBytes, transcodes, finished, savedBytes, encodedFrames, encodedSeconds)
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

func observeQueue(all []v1alpha1.Transcode) {
	transcodes.Reset()
	for _, t := range all {
		phase := t.Status.Phase
		if phase == "" {
			phase = v1alpha1.PhasePending
		}
		transcodes.WithLabelValues(t.Spec.Library, string(phase)).Inc()
	}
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
