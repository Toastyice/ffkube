package controller

import (
	"fmt"
	"testing"
)

// The containers for files without a video.
func TestAudioOnlyRulesAgree(t *testing.T) {
	const (
		opus = "audio: {convertLossless: {codec: opus, bitrate: 128k}}"
		x265 = "video: {pixelFormat: yuv420p, x265: {preset: slow, crf: [{minWidth: 0, value: 20}]}}"
	)
	skip := func(rule string) string { return opus + ", skip: [{" + rule + "}]" }
	for _, tc := range []struct {
		name, container, rest string
		valid                 bool
	}{
		{"opus", "opus", opus, true},
		{"m4a", "m4a", "audio: {convertLossless: {codec: aac, bitrate: 128k}}", true},
		{"mp3", "mp3", "audio: {convertLossless: {codec: mp3, bitrate: 128k}}", true},
		{"flac", "flac", "audio: {convertLossless: {codec: flac}}", true},
		{"only another container", "m4a", "audio: {}", true},
		{"nothing else", "opus", "verify: {maxDurationDrift: 1s}", true},
		{"unknown container", "ogg", opus, false},
		{"everything that is allowed", "opus", "audio: {keepLanguages: [eng], whenNoMatch: Fail, convertLossless: {codec: opus, bitrate: 128k, surroundBitrate: 256k, maxChannels: 6}, " +
			"convertLossy: {from: [mp3, wmav2], codec: opus, bitrate: 96k}, loudness: {target: -16, peaks: Limit}}, " +
			"skip: [{audioCodecs: [mp3], containers: [mp3, m4a, opus, flac, mkv, mp4, mov], maxSize: 1Gi, maxBitrate: 128k, maxDuration: 3m}], " +
			"verify: {maxDurationDrift: 1s, minSavingPercent: 0}, resources: {requests: {cpu: 1}}", true},

		{"mkv without a video", "mkv", opus, false},
		{"mp4 without a video", "mp4", "audio: {}", false},
		{"mov without a video", "mov", "audio: {}", false},
		{"opus with a video", "opus", x265 + ", " + opus, false},
		{"flac with a copied video", "flac", "video: {copy: {}}", false},
		{"m4a with another codec", "m4a", opus, false},
		{"opus with aac", "opus", "audio: {convertLossless: {codec: aac, bitrate: 128k}}", false},
		{"mp3 with lossy opus", "mp3", "audio: {convertLossy: {from: [aac], codec: opus, bitrate: 128k}}", false},
		{"mp3 with one wrong codec", "mp3", "audio: {convertLossless: {codec: mp3, bitrate: 128k}, convertLossy: {from: [aac], codec: opus, bitrate: 128k}}", false},
		{"added stereo", "opus", "audio: {addStereo: {codec: opus, bitrate: 128k}}", false},
		{"default languages", "opus", "audio: {defaultLanguages: [eng]}", false},
		{"subtitle languages", "opus", "subtitles: {keepLanguages: [eng]}", false},
		{"default subtitles", "opus", "subtitles: {defaultLanguages: [eng]}", false},
		{"unsupported subtitles", "opus", "subtitles: {whenUnsupported: Remove}", false},
		{"attachments", "opus", "attachments: Keep", false},
		{"vmaf", "opus", "verify: {vmaf: {}}", false},
		{"a saving", "opus", "verify: {minSavingPercent: 10}", false},
		{"skip by video codec", "opus", skip("codecs: [hevc]"), false},
		{"skip by minimum width", "opus", skip("minWidth: 100"), false},
		{"skip by maximum width", "opus", skip("maxWidth: 100"), false},
		{"skip by pixel format", "opus", skip("pixelFormats: [yuv420p]"), false},
		{"skip by hdr", "opus", skip("hdr: [HDR10]"), false},
		{"skip by interlacing", "opus", skip("interlaced: false"), false},
		{"a second skip rule about the video", "opus", opus + ", skip: [{audioCodecs: [mp3]}, {maxSize: 1Gi, codecs: [hevc]}]", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rulesAgree(t, fmt.Sprintf("apiVersion: ffkube.io/v1alpha1\nkind: TranscodeProfile\nmetadata: {name: rules, namespace: default}\nspec: {container: %s, %s}\n",
				tc.container, tc.rest), tc.valid)
		})
	}
}
