package profile

import (
	"regexp"

	"github.com/Toastyice/ffkube/api/v1alpha1"
)

var upTo8 = regexp.MustCompile(`^([0-7](\.[0-9]{1,2})?|8(\.0{1,2})?)$`)

func validateSVTAV1(x *v1alpha1.SVTAV1Spec, bad func(string, ...any)) {
	const field = "spec.video.svtav1"
	between := func(name string, value, lowest, highest int32) {
		if value < lowest || value > highest {
			bad("%s.%s: must be %d to %d", field, name, lowest, highest)
		}
	}
	between("preset", x.Preset, 1, 9)
	validateCRF(field+".crf", x.CRF, 1, 63, bad)
	switch x.Tune {
	case "", v1alpha1.SVTAV1TuneVQ, v1alpha1.SVTAV1TunePSNR, v1alpha1.SVTAV1TuneSSIM:
	default:
		bad(field + ".tune: must be VQ, PSNR or SSIM")
	}
	if g := x.FilmGrain; g != nil {
		between("filmGrain.level", g.Level, 1, 50)
	}
	between("varianceBoost", x.VarianceBoost, 0, 4) // 0 is "not set" here
	between("luminanceBias", x.LuminanceBias, 0, 100)
	if x.ACBias != "" && !upTo8.MatchString(x.ACBias) {
		bad(field + ".acBias: must be 0 to 8, with at most two decimals")
	}
	between("sharpness", x.Sharpness, -7, 7)
	between("fastDecode", x.FastDecode, 0, 2)
	between("keyframeSeconds", x.KeyframeSeconds, 0, 60) // 0 is "not set" here
	if x.FastDecode > 0 && x.Preset == 9 {
		bad(field + ".fastDecode: has no effect with preset 9")
	}
}
