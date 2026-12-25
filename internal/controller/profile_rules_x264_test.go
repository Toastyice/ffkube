package controller

import (
	"strings"
	"testing"
)

// What x264 ignores or fails on was measured with ffmpeg; see docs/design.md.
func TestX264ProfileRulesAgree(t *testing.T) {
	const crf = "crf: [{minWidth: 0, value: 20}]"
	const medium = "x264: {preset: medium, " + crf
	const x265 = "x265: {preset: slow, " + crf + "}"
	const svtav1 = "svtav1: {preset: 5, " + crf + "}"
	const tenBits = "pixelFormat: yuv420p10le"
	for _, tc := range []struct {
		name, video string
		valid       bool
	}{
		{"smallest block", medium + "}", true},
		{"empty block", "x264: {}", false},
		{"no preset", "x264: {" + crf + "}", false},
		{"no crf", "x264: {preset: medium}", false},
		{"preset of svtav1", "x264: {preset: 5, " + crf + "}", false},
		{"unknown preset", "x264: {preset: slowest, " + crf + "}", false},
		{"fastest preset", "x264: {preset: ultrafast, " + crf + "}", true},
		{"slowest preset", "x264: {preset: placebo, " + crf + "}", true},
		{"unknown option", medium + ", sao: false}", false},
		{"free arguments", medium + `, params: "threads=64"}`, false},
		{"with x265", medium + "}\n    " + x265, false},
		{"with svtav1", medium + "}\n    " + svtav1, false},
		{"all three encoders", medium + "}\n    " + x265 + "\n    " + svtav1, false},

		{"ordered crf", "x264: {preset: medium, crf: [{minWidth: 1801, value: 51}, {minWidth: 100, value: 1}, {minWidth: 0, value: 20}]}", true},
		{"crf 0", "x264: {preset: medium, crf: [{minWidth: 0, value: 0}]}", false},
		{"crf 0 in an earlier rule", "x264: {preset: medium, crf: [{minWidth: 9, value: 0}, {minWidth: 0, value: 20}]}", false},
		{"crf 52", "x264: {preset: medium, crf: [{minWidth: 0, value: 52}]}", false},
		{"crf 0 with 10 bits", tenBits + "\n    x264: {preset: medium, crf: [{minWidth: 0, value: 0}]}", false},
		{"crf without catch-all", "x264: {preset: medium, crf: [{minWidth: 5, value: 20}]}", false},
		{"crf in the wrong order", "x264: {preset: medium, crf: [{minWidth: 5, value: 20}, {minWidth: 9, value: 20}, {minWidth: 0, value: 20}]}", false},
		{"crf rule twice", "x264: {preset: medium, crf: [{minWidth: 0, value: 20}, {minWidth: 0, value: 20}]}", false},
		{"16 crf rules", "x264: {preset: medium, crf: [" + manyCRF(16) + "]}", true},
		{"17 crf rules", "x264: {preset: medium, crf: [" + manyCRF(17) + "]}", false},

		{"all options", medium + `, tune: film, profile: main, level: "4.1", aqMode: AutoVarianceDark, aqStrength: "0.8",
			psyRd: {rd: "1.0", trellis: "0.15"}, deblock: {alpha: -1, beta: -2}, bframes: 3, refs: 4, keyframeSeconds: 5}`, true},
		{"highest values", medium + `, level: "4.2", aqStrength: "3.0", psyRd: {rd: "10", trellis: "10.00"}, deblock: {alpha: 6, beta: 6}, bframes: 16, refs: 16, keyframeSeconds: 60}`, true},
		{"lowest values", medium + `, level: "3.0", aqStrength: "0", psyRd: {rd: "0", trellis: "0.0"}, deblock: {alpha: -6, beta: -6}, bframes: 0, refs: 1, keyframeSeconds: 1}`, true},
		{"tune animation", medium + ", tune: animation}", true},
		{"tune grain", medium + ", tune: grain}", true},
		{"tune stillimage", medium + ", tune: stillimage}", true},
		{"tune fastdecode", medium + ", tune: fastdecode}", true},
		{"tune psnr", medium + ", tune: psnr}", true},
		{"tune ssim", medium + ", tune: ssim}", true},
		{"tune of x265 only", medium + ", tune: zerolatency}", false},
		{"two tunes", medium + `, tune: "film,fastdecode"}`, false},
		{"profile baseline", medium + ", profile: baseline}", true},
		{"profile high", medium + ", profile: high}", false},
		{"profile high10", tenBits + "\n    " + medium + ", profile: high10}", false},
		{"level 3.1", medium + `, level: "3.1"}`, true},
		{"level 3.2", medium + `, level: "3.2"}`, true},
		{"level 4.0", medium + `, level: "4.0"}`, true},
		{"level without a fraction", medium + `, level: "4"}`, false},
		{"level too high", medium + `, level: "5.1"}`, false},
		{"level too low", medium + `, level: "2.2"}`, false},
		{"unknown aqMode", medium + ", aqMode: AutoVarianceEdge}", false},
		{"aqStrength too high", medium + `, aqStrength: "3.01"}`, false},
		{"negative aqStrength", medium + `, aqStrength: "-1"}`, false},
		{"a second option inside aqStrength", medium + `, aqStrength: "1:threads=64"}`, false},
		{"a second option inside psyRd", medium + `, psyRd: {rd: "1:threads=64", trellis: "0"}}`, false},
		{"a third number inside psyRd", medium + `, psyRd: {rd: "1", trellis: "0,5"}}`, false},
		{"a second option inside the tune", medium + `, tune: "film:threads=64"}`, false},
		{"a second option inside the level", medium + `, level: "4.1:threads=64"}`, false},
		{"psyRd as one number", medium + `, psyRd: "1.0"}`, false},
		{"psyRd without trellis", medium + `, psyRd: {rd: "1.0"}}`, false},
		{"psyRd without rd", medium + `, psyRd: {trellis: "0.2"}}`, false},
		{"empty psyRd", medium + `, psyRd: {}}`, false},
		{"psyRd too high", medium + `, psyRd: {rd: "10.01", trellis: "0"}}`, false},
		{"psy trellis too high", medium + `, psyRd: {rd: "1", trellis: "11"}}`, false},
		{"deblock too low", medium + ", deblock: {alpha: -7, beta: 0}}", false},
		{"deblock too high", medium + ", deblock: {alpha: 0, beta: 7}}", false},
		{"deblock with one number", medium + ", deblock: {alpha: 2}}", true},
		{"too many bframes", medium + ", bframes: 17}", false},
		{"negative bframes", medium + ", bframes: -1}", false},
		{"too many refs", medium + ", refs: 17}", false},
		{"negative refs", medium + ", refs: -1}", false},
		{"keyframes too far apart", medium + ", keyframeSeconds: 61}", false},
		{"negative keyframes", medium + ", keyframeSeconds: -1}", false},

		{"strength without aq", medium + `, aqMode: Disabled, aqStrength: "1"}`, false},
		{"aq off", medium + `, aqMode: Disabled}`, true},
		{"aq with no strength", medium + `, aqMode: Variance, aqStrength: "0"}`, false},
		{"aq with no strength, written longer", medium + `, aqMode: AutoVariance, aqStrength: "0.00"}`, false},
		{"aq with little strength", medium + `, aqMode: AutoVariance, aqStrength: "0.01"}`, true},
		{"only a strength of 0", medium + `, aqStrength: "0.0"}`, true},
		{"strength with a preset that turns aq off", "x264: {preset: ultrafast, " + crf + `, aqStrength: "1"}`, false},
		{"the same with a mode", "x264: {preset: ultrafast, " + crf + `, aqMode: Variance, aqStrength: "1"}`, true},
		{"a mode with that preset", "x264: {preset: ultrafast, " + crf + `, aqMode: Variance}`, true},
		{"strength with the next preset", "x264: {preset: superfast, " + crf + `, aqStrength: "1"}`, true},
		{"strength with a tune that turns aq off", medium + `, tune: psnr, aqStrength: "1"}`, false},
		{"the same with a mode", medium + `, tune: psnr, aqMode: AutoVariance, aqStrength: "1"}`, true},
		{"a mode with that tune", medium + `, tune: psnr, aqMode: AutoVariance}`, true},
		{"strength with tune ssim", medium + `, tune: ssim, aqStrength: "1"}`, true},
		{"psyRd with preset ultrafast", "x264: {preset: ultrafast, " + crf + `, psyRd: {rd: "1", trellis: "0"}}`, false},
		{"psyRd with preset superfast", "x264: {preset: superfast, " + crf + `, psyRd: {rd: "1", trellis: "0"}}`, false},
		{"psyRd with preset veryfast", "x264: {preset: veryfast, " + crf + `, psyRd: {rd: "1", trellis: "0"}}`, false},
		{"psyRd with preset faster", "x264: {preset: faster, " + crf + `, psyRd: {rd: "1", trellis: "0"}}`, false},
		{"psyRd with preset fast", "x264: {preset: fast, " + crf + `, psyRd: {rd: "1", trellis: "0"}}`, true},
		{"psyRd with preset placebo", "x264: {preset: placebo, " + crf + `, psyRd: {rd: "1", trellis: "0"}}`, true},
		{"psyRd with tune psnr", medium + `, tune: psnr, psyRd: {rd: "1", trellis: "0"}}`, false},
		{"psyRd with tune ssim", medium + `, tune: ssim, psyRd: {rd: "1", trellis: "0"}}`, false},
		{"psyRd with tune film", medium + `, tune: film, psyRd: {rd: "1", trellis: "0"}}`, true},
		{"bframes with baseline", medium + ", profile: baseline, bframes: 1}", false},
		{"no bframes with baseline", medium + ", profile: baseline, bframes: 0}", true},
		{"bframes with main", medium + ", profile: main, bframes: 3}", true},

		{"10 bits", tenBits + "\n    " + medium + "}", true},
		{"10 bits with a level", tenBits + "\n    " + medium + `, level: "4.1", refs: 4}`, true},
		{"10 bits with baseline", tenBits + "\n    " + medium + ", profile: baseline}", false},
		{"10 bits with main", tenBits + "\n    " + medium + ", profile: main}", false},
		{"hdr", tenBits + "\n    hdr: Keep\n    " + medium + "}", true},
		{"hdr with 8 bits", "hdr: Keep\n    " + medium + "}", false},
		{"interlaced", "interlaced: Deinterlace\n    deinterlace: {output: DoubleRate}\n    " + medium + ", keyframeSeconds: 2}", true},
		{"mp4", medium + ", profile: baseline, level: \"3.0\"}\n  container: mp4", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			video := "pixelFormat: yuv420p\n    " + tc.video
			if rest, found := strings.CutPrefix(tc.video, tenBits); found {
				video = tenBits + rest
			}
			text := "apiVersion: ffkube.io/v1alpha1\nkind: TranscodeProfile\nmetadata: {name: rules, namespace: default}\n" +
				"spec:\n  video:\n    " + video + "\n"
			if !strings.Contains(text, "container:") {
				text += "  container: mkv\n"
			}
			rulesAgree(t, text, tc.valid)
		})
	}
}
