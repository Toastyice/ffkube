package profile

import (
	"regexp"
	"slices"

	"github.com/Toastyice/ffkube/api/v1alpha1"
)

var (
	x265Presets = []string{"ultrafast", "superfast", "veryfast", "faster", "fast", "medium", "slow", "slower", "veryslow", "placebo"}
	x265Tunes   = []string{"", "animation", "grain", "psnr", "ssim", "fastdecode", "zerolatency"}
	x265AQModes = []v1alpha1.X265AQMode{"", v1alpha1.X265AQDisabled, v1alpha1.X265AQVariance,
		v1alpha1.X265AQAutoVariance, v1alpha1.X265AQAutoVarianceDark, v1alpha1.X265AQAutoVarianceEdge}

	upTo3  = regexp.MustCompile(`^([0-2](\.[0-9]{1,2})?|3(\.0{1,2})?)$`)
	upTo5  = regexp.MustCompile(`^([0-4](\.[0-9]{1,2})?|5(\.0{1,2})?)$`)
	upTo50 = regexp.MustCompile(`^([1-4]?[0-9](\.[0-9]{1,2})?|50(\.0{1,2})?)$`)
)

func validateX265(x *v1alpha1.X265Spec, bad func(string, ...any)) {
	const field = "spec.video.x265"
	if !slices.Contains(x265Presets, x.Preset) {
		bad(field+".preset: unknown preset %q", x.Preset)
	}
	if !slices.Contains(x265Tunes, x.Tune) {
		bad(field+".tune: unknown tune %q", x.Tune)
	}
	validateCRF(field+".crf", x.CRF, 0, 51, bad)

	if !slices.Contains(x265AQModes, x.AQMode) {
		bad(field+".aqMode: unknown mode %q", x.AQMode)
	}
	if x.AQStrength != "" && !upTo3.MatchString(x.AQStrength) {
		bad(field + ".aqStrength: must be 0 to 3, with at most two decimals")
	}
	if x.PsyRd != "" && !upTo5.MatchString(x.PsyRd) {
		bad(field + ".psyRd: must be 0 to 5, with at most two decimals")
	}
	if x.PsyRdoq != "" && !upTo50.MatchString(x.PsyRdoq) {
		bad(field + ".psyRdoq: must be 0 to 50, with at most two decimals")
	}
	if d := x.Deblock; d != nil && (d.TC < -6 || d.TC > 6 || d.Beta < -6 || d.Beta > 6) {
		bad(field + ".deblock: tc and beta must be -6 to 6")
	}
	if b := x.BFrames; b != nil && (*b < 0 || *b > 8) {
		bad(field + ".bframes: must be 0 to 8")
	}

	// x265 ignores these, or refuses to start.
	if x.AQMode == v1alpha1.X265AQDisabled && x.AQStrength != "" {
		bad(field + ".aqStrength: has no effect with aqMode Disabled")
	}
	noStrength := x.Preset == "ultrafast" || x.Preset == "superfast" || x.Tune == "psnr"
	if x.AQMode != "" && x.AQMode != v1alpha1.X265AQDisabled && x.AQStrength == "" && noStrength {
		bad(field + ".aqMode: also needs aqStrength here, because this preset or tune sets the strength to 0")
	}
	if x.PsyRdoq != "" && slices.Index(x265Presets, x.Preset) < slices.Index(x265Presets, "slow") {
		bad(field + ".psyRdoq: has no effect with presets faster than slow")
	}
	if b := x.BFrames; b != nil && *b > 4 && x.Preset == "ultrafast" {
		bad(field + ".bframes: preset ultrafast allows at most 4")
	}
	if b := x.BFrames; b != nil && *b > 0 && x.Tune == "zerolatency" {
		bad(field + ".bframes: tune zerolatency does not allow any")
	}
}
