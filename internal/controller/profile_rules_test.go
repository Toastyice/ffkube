package controller

import (
	"fmt"
	"os"
	"strings"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/yaml"

	"github.com/Toastyice/ffkube/internal/profile"
)

// The rules for profiles exist twice: in the CRD for kubectl and Flux, and in
// Go for the converter. Both must give the same answer.
func TestProfileRulesAgree(t *testing.T) {
	const catchAll = "crf: [{minWidth: 0, value: 20}]"
	const small = "x265: {preset: slow, " + catchAll + "}\n  resources: "
	for _, tc := range []struct {
		name, video string
		valid       bool
	}{
		{"smallest profile", "x265: {preset: slow, " + catchAll + "}", true},
		{"mp4", small + "{}\n  container: mp4", true},
		{"unknown container", small + "{}\n  container: avi", false},
		{"unsupported subtitles", small + "{}\n  subtitles: {whenUnsupported: Fail}", true},
		{"unknown subtitle policy", small + "{}\n  subtitles: {whenUnsupported: Keep}", false},
		{"no encoder", "maxWidth: 1920", false},
		{"light denoising", "denoise: Light\n    x265: {preset: slow, " + catchAll + "}", true},
		{"medium denoising", "denoise: Medium\n    x265: {preset: slow, " + catchAll + "}", true},
		{"strong denoising of av1", "denoise: Strong\n    svtav1: {preset: 5, " + catchAll + "}", true},
		{"denoising and film grain", "denoise: Light\n    svtav1: {preset: 5, " + catchAll + ", filmGrain: {level: 8}}", false},
		{"unknown denoising", "denoise: Weak\n    x265: {preset: slow, " + catchAll + "}", false},
		{"black bars", "blackBars: Crop\n    x265: {preset: slow, " + catchAll + "}", true},
		{"unknown word for black bars", "blackBars: Remove\n    x265: {preset: slow, " + catchAll + "}", false},
		{"duration drift", small + "{}\n  verify: {maxDurationDrift: 1ms}", true},
		{"no duration drift", small + "{}\n  verify: {maxDurationDrift: 0s}", false},
		{"skip without codecs", small + "{}\n  skip: [{codecs: []}]", false},
		{"skip without pixelFormats", small + "{}\n  skip: [{pixelFormats: []}]", false},
		{"skip without containers", small + "{}\n  skip: [{containers: []}]", false},
		{"skip without hdr", small + "{}\n  skip: [{hdr: []}]", false},
		{"skip without audioCodecs", small + "{}\n  skip: [{audioCodecs: []}]", false},
		{"skip without audio", small + "{}\n  skip: [{audio: []}]", false},
		{"skip with one empty list", small + "{}\n  skip: [{codecs: [], maxWidth: 100}]", false},
		{"unknown option", "x265: {preset: slow, " + catchAll + ", aqMod: Variance}", false},

		{"hdr with 8 bits", "hdr: Keep\n    x265: {preset: slow, " + catchAll + "}", false},
		{"hdr refused with 8 bits", "hdr: Refuse\n    x265: {preset: slow, " + catchAll + "}", true},
		{"tone mapping with 8 bits", "hdr: ToneMap\n    x265: {preset: slow, " + catchAll + "}", true},
		{"unknown hdr", "hdr: SDR\n    x265: {preset: slow, " + catchAll + "}", false},

		{"deinterlace", "interlaced: Deinterlace\n    x265: {preset: slow, " + catchAll + "}", true},
		{"filter", "interlaced: Deinterlace\n    deinterlace: {filter: yadif}\n    x265: {preset: slow, " + catchAll + "}", true},
		{"default filter", "interlaced: Deinterlace\n    deinterlace: {}\n    x265: {preset: slow, " + catchAll + "}", true},
		{"double rate", "interlaced: Deinterlace\n    deinterlace: {output: DoubleRate}\n    x265: {preset: slow, " + catchAll + "}", true},
		{"restore film", "interlaced: Deinterlace\n    deinterlace: {output: RestoreFilm, filter: yadif}\n    x265: {preset: slow, " + catchAll + "}", true},
		{"unknown output", "interlaced: Deinterlace\n    deinterlace: {output: Film}\n    x265: {preset: slow, " + catchAll + "}", false},
		{"unknown filter", "interlaced: Deinterlace\n    deinterlace: {filter: nnedi}\n    x265: {preset: slow, " + catchAll + "}", false},
		{"filter that is never used", "interlaced: Refuse\n    deinterlace: {filter: yadif}\n    x265: {preset: slow, " + catchAll + "}", false},
		{"filter without interlaced", "deinterlace: {filter: yadif}\n    x265: {preset: slow, " + catchAll + "}", false},
		{"ignore interlacing", "interlaced: Ignore\n    x265: {preset: slow, " + catchAll + "}", true},
		{"unknown interlaced", "interlaced: Keep\n    x265: {preset: slow, " + catchAll + "}", false},

		{"ordered crf", "x265: {preset: slow, crf: [{minWidth: 1801, value: 51}, {minWidth: 100, value: 0}, {minWidth: 0, value: 20}]}", true},
		{"crf too high", "x265: {preset: slow, crf: [{minWidth: 0, value: 52}]}", false},
		{"crf without catch-all", "x265: {preset: slow, crf: [{minWidth: 5, value: 20}]}", false},
		{"crf in the wrong order", "x265: {preset: slow, crf: [{minWidth: 5, value: 20}, {minWidth: 9, value: 20}, {minWidth: 0, value: 20}]}", false},
		{"crf rule twice", "x265: {preset: slow, crf: [{minWidth: 0, value: 20}, {minWidth: 0, value: 20}]}", false},
		{"16 crf rules", "x265: {preset: slow, crf: [" + manyCRF(16) + "]}", true},
		{"17 crf rules", "x265: {preset: slow, crf: [" + manyCRF(17) + "]}", false},

		{"all options", "x265: {preset: slow, tune: animation, " + catchAll + `, aqMode: AutoVarianceDark, aqStrength: "0.8",
			psyRd: "1.5", psyRdoq: "2", deblock: {tc: -1, beta: -2}, sao: false, strongIntraSmoothing: false, bframes: 8}`, true},
		{"highest values", "x265: {preset: slow, " + catchAll + `, aqStrength: "3.0", psyRd: "5.00", psyRdoq: "50", deblock: {tc: 6, beta: -6}}`, true},
		{"unknown aqMode", "x265: {preset: slow, " + catchAll + ", aqMode: Dark}", false},
		{"aqStrength too high", "x265: {preset: slow, " + catchAll + `, aqStrength: "3.1"}`, false},
		{"a second option inside a value", "x265: {preset: slow, " + catchAll + `, psyRd: "1:pools=99"}`, false},
		{"psyRd too high", "x265: {preset: slow, " + catchAll + `, psyRd: "5.01"}`, false},
		{"psyRdoq too high", "x265: {preset: slow, " + catchAll + `, psyRdoq: "51"}`, false},
		{"deblock too low", "x265: {preset: slow, " + catchAll + ", deblock: {tc: -7, beta: 0}}", false},
		{"too many bframes", "x265: {preset: slow, " + catchAll + ", bframes: 9}", false},
		{"negative bframes", "x265: {preset: slow, " + catchAll + ", bframes: -1}", false},

		{"strength without aq", "x265: {preset: slow, " + catchAll + `, aqMode: Disabled, aqStrength: "1"}`, false},
		{"aq with a preset that turns it off", "x265: {preset: superfast, " + catchAll + ", aqMode: Variance}", false},
		{"aq with a tune that turns it off", "x265: {preset: slow, tune: psnr, " + catchAll + ", aqMode: Variance}", false},
		{"the same with a strength", "x265: {preset: superfast, tune: psnr, " + catchAll + `, aqMode: Variance, aqStrength: "1"}`, true},
		{"psyRdoq with a fast preset", "x265: {preset: medium, " + catchAll + `, psyRdoq: "1"}`, false},
		{"5 bframes with ultrafast", "x265: {preset: ultrafast, " + catchAll + ", bframes: 5}", false},
		{"4 bframes with ultrafast", "x265: {preset: ultrafast, " + catchAll + ", bframes: 4}", true},
		{"bframes with zerolatency", "x265: {preset: slow, tune: zerolatency, " + catchAll + ", bframes: 1}", false},
		{"no bframes with zerolatency", "x265: {preset: slow, tune: zerolatency, " + catchAll + ", bframes: 0}", true},

		{"av1", "svtav1: {preset: 5, " + catchAll + "}", true},
		{"both encoders", "x265: {preset: slow, " + catchAll + "}\n    svtav1: {preset: 5, " + catchAll + "}", false},
		{"empty av1 block", "svtav1: {}", false},
		{"av1 without a preset", "svtav1: {" + catchAll + "}", false},
		{"av1 without crf", "svtav1: {preset: 5}", false},
		{"lowest av1 preset", "svtav1: {preset: 1, " + catchAll + "}", true},
		{"highest av1 preset", "svtav1: {preset: 9, " + catchAll + "}", true},
		{"av1 preset 0", "svtav1: {preset: 0, " + catchAll + "}", false},
		{"av1 preset 10", "svtav1: {preset: 10, " + catchAll + "}", false},
		{"av1 preset of x265", "svtav1: {preset: slow, " + catchAll + "}", false},
		{"ordered av1 crf", "svtav1: {preset: 5, crf: [{minWidth: 1801, value: 63}, {minWidth: 0, value: 1}]}", true},
		{"av1 crf 64", "svtav1: {preset: 5, crf: [{minWidth: 0, value: 64}]}", false},
		{"av1 crf 0", "svtav1: {preset: 5, crf: [{minWidth: 0, value: 0}]}", false},
		{"av1 crf without catch-all", "svtav1: {preset: 5, crf: [{minWidth: 5, value: 20}]}", false},
		{"av1 crf in the wrong order", "svtav1: {preset: 5, crf: [{minWidth: 5, value: 20}, {minWidth: 9, value: 20}, {minWidth: 0, value: 20}]}", false},
		{"16 av1 crf rules", "svtav1: {preset: 5, crf: [" + manyCRF(16) + "]}", true},
		{"17 av1 crf rules", "svtav1: {preset: 5, crf: [" + manyCRF(17) + "]}", false},
		{"all av1 options", "svtav1: {preset: 5, " + catchAll + `, tune: VQ, filmGrain: {level: 8, denoise: true}, varianceBoost: 2, luminanceBias: 10, acBias: "1.5", sharpness: -1, fastDecode: 2, keyframeSeconds: 5}`, true},
		{"lowest av1 values", "svtav1: {preset: 5, " + catchAll + `, tune: PSNR, filmGrain: {level: 1}, varianceBoost: 1, luminanceBias: 0, acBias: "0", sharpness: -7, fastDecode: 0, keyframeSeconds: 1}`, true},
		{"highest av1 values", "svtav1: {preset: 5, " + catchAll + `, tune: SSIM, filmGrain: {level: 50}, varianceBoost: 4, luminanceBias: 100, acBias: "8.00", sharpness: 7, keyframeSeconds: 60}`, true},
		{"unknown av1 option", "svtav1: {preset: 5, " + catchAll + `, psyRd: "1"}`, false},
		{"unknown av1 tune", "svtav1: {preset: 5, " + catchAll + `, tune: IQ}`, false},
		{"no grain level", "svtav1: {preset: 5, " + catchAll + `, filmGrain: {}}`, false},
		{"grain too strong", "svtav1: {preset: 5, " + catchAll + `, filmGrain: {level: 51}}`, false},
		{"variance boost too strong", "svtav1: {preset: 5, " + catchAll + `, varianceBoost: 5}`, false},
		{"luminance bias too high", "svtav1: {preset: 5, " + catchAll + `, luminanceBias: 101}`, false},
		{"negative luminance bias", "svtav1: {preset: 5, " + catchAll + `, luminanceBias: -1}`, false},
		{"acBias too high", "svtav1: {preset: 5, " + catchAll + `, acBias: "8.1"}`, false},
		{"a second av1 option inside a value", "svtav1: {preset: 5, " + catchAll + `, acBias: "1:lp=6"}`, false},
		{"too sharp", "svtav1: {preset: 5, " + catchAll + `, sharpness: 8}`, false},
		{"too soft", "svtav1: {preset: 5, " + catchAll + `, sharpness: -8}`, false},
		{"fastDecode too high", "svtav1: {preset: 5, " + catchAll + `, fastDecode: 3}`, false},
		{"keyframes too far apart", "svtav1: {preset: 5, " + catchAll + `, keyframeSeconds: 61}`, false},
		{"negative keyframes", "svtav1: {preset: 5, " + catchAll + `, keyframeSeconds: -1}`, false},
		{"fastDecode with preset 9", "svtav1: {preset: 9, " + catchAll + ", fastDecode: 1}", false},
		{"fastDecode with preset 8", "svtav1: {preset: 8, " + catchAll + ", fastDecode: 1}", true},
		{"fastDecode off with preset 9", "svtav1: {preset: 9, " + catchAll + ", fastDecode: 0}", true},

		{"aac", small + "{}\n  audio: {convertLossless: {codec: aac, bitrate: 128k}}", true},
		{"opus", small + "{}\n  audio: {convertLossless: {codec: opus, bitrate: 128k}}", true},
		{"ac3", small + "{}\n  audio: {convertLossless: {codec: ac3, bitrate: 128k}}", true},
		{"eac3", small + "{}\n  audio: {convertLossless: {codec: eac3, bitrate: 128k}}", true},
		{"flac", small + "{}\n  audio: {convertLossless: {codec: flac}}", true},
		{"flac in stereo", small + "{}\n  audio: {convertLossless: {codec: flac, maxChannels: 2}}", true},
		{"flac with a bitrate", small + "{}\n  audio: {convertLossless: {codec: flac, bitrate: 128k}}", false},
		{"flac with a surround bitrate", small + "{}\n  audio: {convertLossless: {codec: flac, surroundBitrate: 128k}}", false},
		{"opus without a bitrate", small + "{}\n  audio: {convertLossless: {codec: opus}}", false},
		{"only a surround bitrate", small + "{}\n  audio: {convertLossless: {codec: opus, surroundBitrate: 256k}}", false},
		{"unknown audio codec", small + "{}\n  audio: {convertLossless: {codec: vorbis, bitrate: 128k}}", false},
		{"mp3", small + "{}\n  audio: {convertLossless: {codec: mp3, bitrate: 320k}}", true},
		{"mp3 without a bitrate", small + "{}\n  audio: {convertLossless: {codec: mp3}}", false},
		{"mp3 with a surround bitrate", small + "{}\n  audio: {convertLossless: {codec: mp3, bitrate: 128k, surroundBitrate: 256k}}", false},
		{"no audio codec", small + "{}\n  audio: {convertLossless: {bitrate: 128k}}", false},
		{"audio bitrate without a unit", small + "{}\n  audio: {convertLossless: {codec: aac, bitrate: \"128\"}}", false},
		{"bad surround bitrate", small + "{}\n  audio: {convertLossless: {codec: aac, bitrate: 128k, surroundBitrate: 1M}}", false},
		{"surround bitrate", small + "{}\n  audio: {convertLossless: {codec: opus, bitrate: 128k, surroundBitrate: 256k, maxChannels: 6}}", true},
		{"surround bitrate for stereo", small + "{}\n  audio: {convertLossless: {codec: opus, bitrate: 128k, surroundBitrate: 256k, maxChannels: 2}}", false},
		{"3 channels", small + "{}\n  audio: {convertLossless: {codec: opus, bitrate: 128k, maxChannels: 3}}", false},
		{"lossy audio", small + "{}\n  audio: {convertLossy: {from: [dts, mp2, wmapro], codec: opus, bitrate: 128k, surroundBitrate: 256k}}", true},
		{"lossy audio from nothing", small + "{}\n  audio: {convertLossy: {codec: opus, bitrate: 128k}}", false},
		{"lossy audio from an empty list", small + "{}\n  audio: {convertLossy: {from: [], codec: opus, bitrate: 128k}}", false},
		{"lossy audio from a lossless codec", small + "{}\n  audio: {convertLossy: {from: [truehd], codec: opus, bitrate: 128k}}", false},
		{"lossy audio to flac", small + "{}\n  audio: {convertLossy: {from: [dts], codec: flac}}", false},
		{"lossy audio without a bitrate", small + "{}\n  audio: {convertLossy: {from: [dts], codec: opus}}", false},
		{"lossy audio with an unknown option", small + "{}\n  audio: {convertLossy: {from: [dts], codec: opus, bitrate: 128k, vbr: true}}", false},
		{"add stereo", small + "{}\n  audio: {addStereo: {codec: aac, bitrate: 160k}}", true},
		{"add stereo to all", small + "{}\n  audio: {convertLossless: {codec: opus, bitrate: 320k}, addStereo: {codec: eac3, bitrate: 160k}}", true},
		{"loudness of added stereo", small + "{}\n  audio: {addStereo: {codec: aac, bitrate: 160k}, loudness: {target: -18, peaks: Limit}}", true},
		{"loudness of lossless audio", small + "{}\n  audio: {convertLossless: {codec: opus, bitrate: 128k}, loudness: {target: -31}}", true},
		{"loudness of lossy audio", small + "{}\n  audio: {convertLossy: {from: [dts], codec: opus, bitrate: 128k}, loudness: {target: -14, peaks: Keep}}", true},
		{"loudness of nothing", small + "{}\n  audio: {loudness: {target: -18}}", false},
		{"loudness of flac", small + "{}\n  audio: {convertLossless: {codec: flac}, loudness: {target: -18}}", false},
		{"loudness of flac and added stereo", small + "{}\n  audio: {convertLossless: {codec: flac}, addStereo: {codec: aac, bitrate: 160k}, loudness: {target: -18}}", true},
		{"loudness without a target", small + "{}\n  audio: {addStereo: {codec: aac, bitrate: 160k}, loudness: {}}", false},
		{"loudness too high", small + "{}\n  audio: {addStereo: {codec: aac, bitrate: 160k}, loudness: {target: -13}}", false},
		{"loudness too low", small + "{}\n  audio: {addStereo: {codec: aac, bitrate: 160k}, loudness: {target: -32}}", false},
		{"loudness with unknown peaks", small + "{}\n  audio: {addStereo: {codec: aac, bitrate: 160k}, loudness: {target: -18, peaks: Cut}}", false},
		{"add stereo without a codec", small + "{}\n  audio: {addStereo: {bitrate: 160k}}", false},
		{"add stereo without a bitrate", small + "{}\n  audio: {addStereo: {codec: aac}}", false},
		{"add stereo as flac", small + "{}\n  audio: {addStereo: {codec: flac, bitrate: 160k}}", false},
		{"add stereo with a bad bitrate", small + "{}\n  audio: {addStereo: {codec: aac, bitrate: 1M}}", false},
		{"add stereo with more channels", small + "{}\n  audio: {addStereo: {codec: aac, bitrate: 160k, maxChannels: 6}}", false},

		{"vp9", "vp9: {speed: 2, " + catchAll + "}", true},
		{"vp9 and x265", "x265: {preset: slow, " + catchAll + "}\n    vp9: {speed: 2, " + catchAll + "}", false},
		{"vp9 and av1", "svtav1: {preset: 5, " + catchAll + "}\n    vp9: {speed: 2, " + catchAll + "}", false},
		{"vp9 and h264", "x264: {preset: slow, " + catchAll + "}\n    vp9: {speed: 2, " + catchAll + "}", false},
		{"all four encoders", "x264: {preset: slow, " + catchAll + "}\n    x265: {preset: slow, " + catchAll + "}\n    svtav1: {preset: 5, " + catchAll + "}\n    vp9: {speed: 2, " + catchAll + "}", false},
		{"empty vp9 block", "vp9: {}", false},
		{"vp9 without a speed", "vp9: {" + catchAll + "}", false},
		{"vp9 without crf", "vp9: {speed: 2}", false},
		{"lowest vp9 speed", "vp9: {speed: 1, " + catchAll + "}", true},
		{"highest vp9 speed", "vp9: {speed: 4, " + catchAll + "}", true},
		{"vp9 speed 0", "vp9: {speed: 0, " + catchAll + "}", false},
		{"vp9 speed 5", "vp9: {speed: 5, " + catchAll + "}", false},
		{"negative vp9 speed", "vp9: {speed: -2, " + catchAll + "}", false},
		{"vp9 preset of x265", "vp9: {speed: slow, " + catchAll + "}", false},
		{"vp9 with the preset of av1", "vp9: {preset: 2, " + catchAll + "}", false},
		{"ordered vp9 crf", "vp9: {speed: 2, crf: [{minWidth: 1801, value: 63}, {minWidth: 0, value: 0}]}", true},
		{"vp9 crf 64", "vp9: {speed: 2, crf: [{minWidth: 0, value: 64}]}", false},
		{"vp9 crf -1", "vp9: {speed: 2, crf: [{minWidth: 0, value: -1}]}", false},
		{"vp9 crf without catch-all", "vp9: {speed: 2, crf: [{minWidth: 5, value: 20}]}", false},
		{"vp9 crf in the wrong order", "vp9: {speed: 2, crf: [{minWidth: 5, value: 20}, {minWidth: 9, value: 20}, {minWidth: 0, value: 20}]}", false},
		{"vp9 crf rule twice", "vp9: {speed: 2, crf: [{minWidth: 0, value: 20}, {minWidth: 0, value: 20}]}", false},
		{"16 vp9 crf rules", "vp9: {speed: 2, crf: [" + manyCRF(16) + "]}", true},
		{"17 vp9 crf rules", "vp9: {speed: 2, crf: [" + manyCRF(17) + "]}", false},
		{"all vp9 options", "vp9: {speed: 2, " + catchAll + ", tuneContent: Film, aqMode: Variance, sharpness: 2, keyframeSeconds: 5}", true},
		{"lowest vp9 values", "vp9: {speed: 2, " + catchAll + ", aqMode: Complexity, sharpness: 0, keyframeSeconds: 1}", true},
		{"highest vp9 values", "vp9: {speed: 2, " + catchAll + ", sharpness: 7, keyframeSeconds: 60}", true},
		{"unknown vp9 option", "vp9: {speed: 2, " + catchAll + ", lagInFrames: 25}", false},
		{"vp9 content the encoder ignores", "vp9: {speed: 2, " + catchAll + ", tuneContent: Screen}", false},
		{"vp9 content in small letters", "vp9: {speed: 2, " + catchAll + ", tuneContent: film}", false},
		{"vp9 aq for live video", "vp9: {speed: 2, " + catchAll + ", aqMode: Cyclic}", false},
		{"vp9 aq as a number", "vp9: {speed: 2, " + catchAll + ", aqMode: 1}", false},
		{"an ffmpeg option inside a vp9 value", "vp9: {speed: 2, " + catchAll + `, aqMode: "1 -b:v 1M"}`, false},
		{"vp9 too sharp", "vp9: {speed: 2, " + catchAll + ", sharpness: 8}", false},
		{"vp9 negative sharpness", "vp9: {speed: 2, " + catchAll + ", sharpness: -1}", false},
		{"vp9 keyframes too far apart", "vp9: {speed: 2, " + catchAll + ", keyframeSeconds: 61}", false},
		{"vp9 negative keyframes", "vp9: {speed: 2, " + catchAll + ", keyframeSeconds: -1}", false},
		{"vp9 in mp4", "vp9: {speed: 2, " + catchAll + "}\n  container: mp4", true},

		{"all resources", small + `{requests: {cpu: 500m, memory: 4Gi}, limits: {cpu: 6, memory: "8589934592"}}`, true},
		{"equal resources in other units", small + "{requests: {cpu: 1000m, memory: 1024Mi}, limits: {cpu: 1, memory: 1Gi}}", true},
		{"only a request", small + "{requests: {memory: 256Mi}}", true},
		{"only a limit", small + `{limits: {cpu: "2.5"}}`, true},
		{"cpu in one list, memory in the other", small + "{requests: {cpu: 4}, limits: {memory: 4Gi}}", true},
		{"no cpu", small + "{requests: {cpu: 0}}", false},
		{"negative cpu", small + "{limits: {cpu: -1}}", false},
		{"memory without a unit", small + "{limits: {memory: 6}}", false},
		{"memory below the minimum", small + "{requests: {memory: 255Mi}}", false},
		{"cpu request above the limit", small + "{requests: {cpu: 1100m}, limits: {cpu: 1}}", false},
		{"memory request above the limit", small + "{requests: {memory: 1025Mi}, limits: {memory: 1Gi}}", false},
		{"no quantity", small + "{limits: {memory: much}}", false},
		{"other resources", small + "{limits: {ephemeral-storage: 1Gi}}", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			text := "apiVersion: ffkube.io/v1alpha1\nkind: TranscodeProfile\nmetadata: {name: rules, namespace: default}\n" +
				"spec:\n  video:\n    pixelFormat: yuv420p\n    " + tc.video + "\n"
			if !strings.Contains(text, "container:") {
				text += "  container: mkv\n"
			}
			rulesAgree(t, text, tc.valid)
		})
	}
}

// rulesAgree gives a profile to the converter and to the API server.
func rulesAgree(t *testing.T, text string, valid bool) {
	if _, err := profile.Parse([]byte(text)); (err == nil) != valid {
		t.Errorf("converter: got %v, want valid = %v", err, valid)
	}
	if os.Getenv("KUBEBUILDER_ASSETS") == "" {
		t.Skip("KUBEBUILDER_ASSETS is not set, use make test")
	}
	p := plane()
	if p.err != nil {
		t.Fatal(p.err)
	}
	admin, err := client.New(p.cfg, client.Options{Scheme: p.scheme, FieldValidation: metav1.FieldValidationStrict})
	if err != nil {
		t.Fatal(err)
	}
	var o unstructured.Unstructured
	if err := yaml.Unmarshal([]byte(text), &o.Object); err != nil {
		t.Fatal(err)
	}
	if err := admin.Create(t.Context(), &o, client.DryRunAll); (err == nil) != valid {
		t.Errorf("API server: got %v, want valid = %v", err, valid)
	}
}

// manyCRF returns n rules in the right order.
func manyCRF(n int) string {
	var rules []string
	for i := n - 1; i >= 0; i-- {
		rules = append(rules, fmt.Sprintf("{minWidth: %d, value: 20}", i))
	}
	return strings.Join(rules, ", ")
}
