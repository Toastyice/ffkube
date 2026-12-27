package controller

import (
	"fmt"
	"strings"
	"testing"
)

// The modes that do not simply encode to a smaller file: copy, ffv1 and prores, and
// what belongs to them.
func TestModeRulesAgree(t *testing.T) {
	const (
		crf    = "crf: [{minWidth: 0, value: 20}]"
		x265   = "pixelFormat: yuv420p, x265: {preset: slow, " + crf + "}"
		x264   = "pixelFormat: yuv420p, x264: {preset: slow, " + crf + "}"
		svtav1 = "pixelFormat: yuv420p, svtav1: {preset: 5, " + crf + "}"
		vp9    = "pixelFormat: yuv420p, vp9: {speed: 2, " + crf + "}"
		ffv1   = "ffv1: {}"
		prores = "prores: {profile: HQ}"
		disk   = "resources: {scratch: 100Gi}"
	)
	target := func(lowest, highest int) string {
		return fmt.Sprintf(", targetVMAF: {score: 95, minCRF: %d, maxCRF: %d}", lowest, highest)
	}
	for _, tc := range []struct {
		name, container, video, rest string
		valid                        bool
	}{
		{"copy to mkv", "mkv", "copy: {}", "", true},
		{"copy to mp4", "mp4", "copy: {}", "", true},
		{"copy to mov", "mov", "copy: {}", "", true},
		{"copy with everything that is allowed", "mkv", "copy: {}", "audio: {convertLossless: {codec: flac}}, subtitles: {whenUnsupported: Fail}, attachments: Remove, verify: {maxDurationDrift: 1s, minSavingPercent: 0}, " + disk, true},
		{"copy with an option", "mkv", "copy: {fast: true}", "", false},
		{"copy with a pixel format", "mkv", "copy: {}, pixelFormat: yuv420p", "", false},
		{"copy with a width", "mkv", "copy: {}, maxWidth: 1920", "", false},
		{"copy with black bars cut off", "mkv", "copy: {}, blackBars: Crop", "", false},
		{"copy with black bars kept", "mkv", "copy: {}, blackBars: Keep", "", false},
		{"copy with hdr Keep", "mkv", "copy: {}, hdr: Keep", "", false},
		{"copy with hdr Refuse", "mkv", "copy: {}, hdr: Refuse", "", false},
		{"copy with interlaced Ignore", "mkv", "copy: {}, interlaced: Ignore", "", false},
		{"copy with interlaced Refuse", "mkv", "copy: {}, interlaced: Refuse", "", false},
		{"copy with deinterlace", "mkv", "copy: {}, interlaced: Deinterlace, deinterlace: {}", "", false},
		{"copy with only the deinterlace block", "mkv", "copy: {}, deinterlace: {}", "", false},
		{"copy with vmaf", "mkv", "copy: {}", "verify: {vmaf: {}}", false},
		{"copy with a saving", "mkv", "copy: {}", "verify: {minSavingPercent: 1}", false},
		{"copy with skip", "mkv", "copy: {}", "skip: [{codecs: [hevc], maxSize: 1Gi}]", false},
		{"copy and x265", "mkv", "copy: {}, " + x265, "", false},
		{"copy and ffv1", "mkv", "copy: {}, ffv1: {}", disk, false},

		{"target with x265", "mkv", x265 + target(1, 51), "", true},
		{"target with x264", "mkv", x264 + target(20, 20), "", true},
		{"target with svtav1", "mkv", svtav1 + target(1, 63), "", true},
		{"target with vp9", "mkv", vp9 + target(1, 63), "", true},
		{"target with ffv1", "mkv", ffv1 + target(1, 51), disk, false},
		{"target with copy", "mkv", "copy: {}" + target(1, 51), "", false},
		{"target with prores", "mkv", prores + target(1, 51), disk, false},
		{"target too high for x265", "mkv", x265 + target(1, 52), "", false},
		{"target too high for x264", "mkv", x264 + target(1, 52), "", false},
		{"target too high for svtav1", "mkv", svtav1 + target(1, 64), "", false},
		{"target from 0", "mkv", x265 + target(0, 20), "", false},
		{"target the wrong way round", "mkv", x265 + target(21, 20), "", false},
		{"target without limits", "mkv", x265 + ", targetVMAF: {score: 95}", "", false},
		{"target of 100", "mkv", x265 + ", targetVMAF: {score: 100, minCRF: 10, maxCRF: 20}", "", false},
		{"target of 49", "mkv", x265 + ", targetVMAF: {score: 49, minCRF: 10, maxCRF: 20}", "", false},
		{"target with film grain", "mkv", "pixelFormat: yuv420p, svtav1: {preset: 5, filmGrain: {level: 8}, " + crf + "}" + target(1, 63), "", false},

		{"ffv1", "mkv", ffv1, disk, true},
		{"ffv1 with everything that is allowed", "mkv", ffv1 + ", hdr: Keep, interlaced: Ignore", "skip: [{codecs: [ffv1], maxSize: 1Gi}], verify: {minSavingPercent: 5}, " + disk, true},
		{"ffv1 with hdr Refuse", "mkv", ffv1 + ", hdr: Refuse", disk, true},
		{"ffv1 with denoising", "mkv", ffv1 + ", denoise: Light", disk, false},
		{"copy with denoising", "mkv", "copy: {}, denoise: Light", "", false},
		{"prores with denoising", "mov", prores + ", denoise: Light", disk, true},
		{"ffv1 with tone mapping", "mkv", ffv1 + ", hdr: ToneMap", disk, false},
		{"prores with tone mapping", "mov", prores + ", hdr: ToneMap", disk, true},
		{"copy with tone mapping", "mkv", "copy: {}, hdr: ToneMap", "", false},
		{"ffv1 with black bars kept", "mkv", ffv1 + ", blackBars: Keep", disk, true},
		{"ffv1 with black bars cut off", "mkv", ffv1 + ", blackBars: Crop", disk, false},
		{"ffv1 with an option", "mkv", "ffv1: {level: 3}", disk, false},
		{"ffv1 without scratch", "mkv", ffv1, "", false},
		{"ffv1 with other resources only", "mkv", ffv1, "resources: {requests: {cpu: 2}}", false},
		{"ffv1 to mp4", "mp4", ffv1, disk, false},
		{"ffv1 to mov", "mov", ffv1, disk, false},
		{"ffv1 with a pixel format", "mkv", ffv1 + ", pixelFormat: yuv420p", disk, false},
		{"ffv1 with a width", "mkv", ffv1 + ", maxWidth: 1920", disk, false},
		{"ffv1 with interlaced Refuse", "mkv", ffv1 + ", interlaced: Refuse", disk, false},
		{"ffv1 with interlaced Deinterlace", "mkv", ffv1 + ", interlaced: Deinterlace", disk, false},
		{"ffv1 with deinterlace", "mkv", ffv1 + ", interlaced: Deinterlace, deinterlace: {}", disk, false},
		{"ffv1 with vmaf", "mkv", ffv1, "verify: {vmaf: {}}, " + disk, false},

		{"prores to mov", "mov", prores, disk, true},
		{"prores to mkv", "mkv", prores, disk, true},
		{"prores to mp4", "mp4", prores, disk, false},
		{"prores Proxy", "mov", "prores: {profile: Proxy}", disk, true},
		{"prores LT", "mov", "prores: {profile: LT}", disk, true},
		{"prores Standard", "mov", "prores: {profile: Standard}", disk, true},
		{"prores 4444", "mov", "prores: {profile: '4444'}", disk, false},
		{"prores without a profile", "mov", "prores: {}", disk, false},
		{"prores with everything that is allowed", "mov", prores + ", hdr: Keep, interlaced: Deinterlace, deinterlace: {filter: yadif}, maxWidth: 1920", "verify: {vmaf: {}, minSavingPercent: 5}, " + disk, true},
		{"prores without scratch", "mov", prores, "", false},
		{"prores with a pixel format", "mov", prores + ", pixelFormat: yuv420p10le", disk, false},
		{"prores and ffv1", "mkv", prores + ", " + ffv1, disk, false},

		{"x265 without a pixel format", "mkv", "x265: {preset: slow, " + crf + "}", "", false},
		{"svtav1 without a pixel format", "mkv", "svtav1: {preset: 5, " + crf + "}", "", false},
		{"x264 without a pixel format", "mkv", "x264: {preset: slow, " + crf + "}", "", false},
		{"x264 with a profile, without a pixel format", "mkv", "x264: {preset: slow, profile: main, " + crf + "}", "", false},
		{"vp9 without a pixel format", "mkv", "vp9: {speed: 2, " + crf + "}", "", false},
		{"hdr Keep without a pixel format", "mkv", "hdr: Keep, x265: {preset: slow, " + crf + "}", "", false},

		{"x265 to mov", "mov", x265, "", true},
		{"x264 to mov", "mov", x264, "", true},
		{"svtav1 to mov", "mov", svtav1, "", false},
		{"vp9 to mov", "mov", vp9, "", false},

		{"no skip rule", "mkv", x265, "skip: []", true},
		{"copy with no skip rule", "mkv", "copy: {}", "skip: []", true},
		{"skip with everything", "mkv", x265, "skip: [{codecs: [hevc], maxSize: 1Gi, maxBitrate: 1500k, minWidth: 1, maxWidth: 1, maxDuration: 1h, pixelFormats: [yuv420p], containers: [mkv, mp4, mov], hdr: [HDR10, HDR10Plus, HLG, DolbyVision], audioCodecs: [pcm, dts-hd], audio: [Atmos, DTSX], interlaced: false}]", true},
		{"skip in the old form", "mkv", x265, "skip: {codecs: [hevc], maxSize: 1Gi}", false},
		{"skip everything", "mkv", x265, "skip: [{}]", false},
		{"skip with only interlaced false", "mkv", x265, "skip: [{interlaced: false}]", true},
		{"skip with a typo", "mkv", x265, "skip: [{codec: [hevc]}]", false},
		{"skip bitrate without a unit", "mkv", x265, "skip: [{maxBitrate: '4000000'}]", false},
		{"skip bitrate with a fraction", "mkv", x265, "skip: [{maxBitrate: 1.5M}]", false},
		{"skip size 0", "mkv", x265, "skip: [{maxSize: 0}]", false},
		{"skip duration 0", "mkv", x265, "skip: [{maxDuration: 0s}]", false},
		{"skip widths in the wrong order", "mkv", x265, "skip: [{minWidth: 2, maxWidth: 1}]", false},
		{"skip negative width", "mkv", x265, "skip: [{maxWidth: -1}]", false},
		{"skip unknown container", "mkv", x265, "skip: [{containers: [webm]}]", false},
		{"skip unknown hdr", "mkv", x265, "skip: [{hdr: [HDR10+]}]", false},
		{"skip unknown audio", "mkv", x265, "skip: [{audio: [atmos]}]", false},
		{"10 skip rules", "mkv", x265, "skip: [" + strings.Repeat("{codecs: [hevc]}, ", 10) + "]", true},
		{"11 skip rules", "mkv", x265, "skip: [" + strings.Repeat("{codecs: [hevc]}, ", 11) + "]", false},

		{"smallest scratch", "mkv", x265, "resources: {scratch: 1Gi}", true},
		{"scratch as a number", "mkv", x265, "resources: {scratch: 1073741824}", true},
		{"scratch below the minimum", "mkv", x265, "resources: {scratch: 1023Mi}", false},
		{"scratch without a unit", "mkv", x265, "resources: {scratch: 100}", false},
		{"negative scratch", "mkv", x265, "resources: {scratch: -5Gi}", false},

		{"pcm", "mkv", x265, "audio: {convertLossless: {codec: pcm}}", true},
		{"pcm in mov, also from lossy, in stereo", "mov", x265, "audio: {convertLossless: {codec: pcm}, convertLossy: {from: [aac], codec: pcm, maxChannels: 2}}", true},
		{"lossless to pcm in mp4", "mp4", x265, "audio: {convertLossless: {codec: pcm}}", false},
		{"lossy to pcm in mp4", "mp4", x265, "audio: {convertLossy: {from: [aac], codec: pcm}}", false},
		{"aac in mp4", "mp4", x265, "audio: {convertLossless: {codec: aac, bitrate: 128k}, convertLossy: {from: [dts], codec: aac, bitrate: 128k}}", true},
		{"pcm with a bitrate", "mkv", x265, "audio: {convertLossless: {codec: pcm, bitrate: 128k}}", false},
		{"pcm with a surround bitrate", "mkv", x265, "audio: {convertLossless: {codec: pcm, surroundBitrate: 128k}}", false},
		{"loudness of lossy audio as pcm", "mov", x265, "audio: {convertLossy: {from: [aac], codec: pcm}, loudness: {target: -18}}", false},
		{"added stereo as pcm", "mkv", x265, "audio: {addStereo: {codec: pcm, bitrate: 160k}}", false},
		{"the name of a kind of pcm", "mkv", x265, "audio: {convertLossless: {codec: pcm_s16le}}", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			spec := strings.TrimSuffix("container: "+tc.container+", video: {"+tc.video+"}, "+tc.rest, ", ")
			rulesAgree(t, "apiVersion: ffkube.io/v1alpha1\nkind: TranscodeProfile\nmetadata: {name: rules, namespace: default}\nspec: {"+spec+"}\n", tc.valid)
		})
	}
}
