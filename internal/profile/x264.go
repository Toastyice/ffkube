package profile

import (
	"regexp"
	"slices"
	"strconv"

	"github.com/Toastyice/ffkube/api/v1alpha1"
)

var (
	x264Presets  = []string{"ultrafast", "superfast", "veryfast", "faster", "fast", "medium", "slow", "slower", "veryslow", "placebo"}
	x264Tunes    = []string{"", "film", "animation", "grain", "stillimage", "psnr", "ssim", "fastdecode"}
	x264Profiles = []string{"", "baseline", "main"}
	x264Levels   = []string{"", "3.0", "3.1", "3.2", "4.0", "4.1", "4.2"}
	x264AQModes  = []v1alpha1.X264AQMode{"", v1alpha1.X264AQDisabled, v1alpha1.X264AQVariance,
		v1alpha1.X264AQAutoVariance, v1alpha1.X264AQAutoVarianceDark}

	upTo10 = regexp.MustCompile(`^([0-9](\.[0-9]{1,2})?|10(\.0{1,2})?)$`)
)

func validateX264(x *v1alpha1.X264Spec, pixelFormat string, bad func(string, ...any)) {
	const field = "spec.video.x264"
	if !slices.Contains(x264Presets, x.Preset) {
		bad(field+".preset: unknown preset %q", x.Preset)
	}
	if !slices.Contains(x264Tunes, x.Tune) {
		bad(field+".tune: unknown tune %q", x.Tune)
	}
	// 0 would be lossless with 8 bits, in a form that few players know.
	validateCRF(field+".crf", x.CRF, 1, 51, bad)
	if !slices.Contains(x264Profiles, x.Profile) {
		bad(field + ".profile: must be baseline or main")
	}
	if !slices.Contains(x264Levels, x.Level) {
		bad(field + ".level: must be 3.0, 3.1, 3.2, 4.0, 4.1 or 4.2")
	}
	if !slices.Contains(x264AQModes, x.AQMode) {
		bad(field+".aqMode: unknown mode %q", x.AQMode)
	}
	strength := x.AQStrength != "" && upTo3.MatchString(x.AQStrength)
	if x.AQStrength != "" && !strength {
		bad(field + ".aqStrength: must be 0 to 3, with at most two decimals")
	}
	if p := x.PsyRd; p != nil && (!upTo10.MatchString(p.RD) || !upTo10.MatchString(p.Trellis)) {
		bad(field + ".psyRd: rd and trellis must be 0 to 10, with at most two decimals")
	}
	if d := x.Deblock; d != nil && (d.Alpha < -6 || d.Alpha > 6 || d.Beta < -6 || d.Beta > 6) {
		bad(field + ".deblock: alpha and beta must be -6 to 6")
	}
	if b := x.BFrames; b != nil && (*b < 0 || *b > 16) {
		bad(field + ".bframes: must be 0 to 16")
	}
	if x.Refs < 0 || x.Refs > 16 { // 0 is "not set" here
		bad(field + ".refs: must be 1 to 16")
	}
	if x.KeyframeSeconds < 0 || x.KeyframeSeconds > 60 { // 0 is "not set" here
		bad(field + ".keyframeSeconds: must be 1 to 60")
	}

	// x264 ignores these, or refuses to start.
	if x.Profile != "" && pixelFormat != "yuv420p" {
		bad(field + ".profile: is only for the 8-bit pixelFormat yuv420p")
	}
	if x.AQMode == v1alpha1.X264AQDisabled && x.AQStrength != "" {
		bad(field + ".aqStrength: has no effect with aqMode Disabled")
	}
	if value, _ := strconv.ParseFloat(x.AQStrength, 64); strength && value == 0 && x.AQMode != "" && x.AQMode != v1alpha1.X264AQDisabled {
		bad(field + ".aqStrength: 0 turns aqMode off; use aqMode Disabled instead")
	}
	if x.AQStrength != "" && x.AQMode == "" && (x.Preset == "ultrafast" || x.Tune == "psnr") {
		bad(field + ".aqStrength: also needs aqMode here, because this preset or tune turns it off")
	}
	if x.PsyRd != nil && slices.Index(x264Presets, x.Preset) < slices.Index(x264Presets, "fast") {
		bad(field + ".psyRd: has no effect with presets faster than fast")
	}
	if x.PsyRd != nil && (x.Tune == "psnr" || x.Tune == "ssim") {
		bad(field + ".psyRd: has no effect with tune psnr or ssim")
	}
	if b := x.BFrames; b != nil && *b > 0 && x.Profile == "baseline" {
		bad(field + ".bframes: profile baseline does not allow any")
	}
}
