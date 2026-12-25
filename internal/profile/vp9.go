package profile

import "github.com/Toastyice/ffkube/api/v1alpha1"

func validateVP9(x *v1alpha1.VP9Spec, bad func(string, ...any)) {
	const field = "spec.video.vp9"
	between := func(name string, value, lowest, highest int32) {
		if value < lowest || value > highest {
			bad("%s.%s: must be %d to %d", field, name, lowest, highest)
		}
	}
	between("speed", x.Speed, 1, 4)
	validateCRF(field+".crf", x.CRF, 0, 63, bad)
	switch x.TuneContent {
	case "", v1alpha1.VP9TuneContentFilm:
	default:
		bad(field + ".tuneContent: must be Film")
	}
	switch x.AQMode {
	case "", v1alpha1.VP9AQVariance, v1alpha1.VP9AQComplexity:
	default:
		bad(field + ".aqMode: must be Variance or Complexity")
	}
	between("sharpness", x.Sharpness, 0, 7)
	between("keyframeSeconds", x.KeyframeSeconds, 0, 60) // 0 is "not set" here
}
