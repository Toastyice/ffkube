package profile

import (
	"slices"

	"github.com/Toastyice/ffkube/api/v1alpha1"
)

var lossyCodecs = []v1alpha1.LossyAudioCodec{"aac", "ac3", "eac3", "dts", "mp2", "mp3", "opus", "vorbis", "wmav1", "wmav2", "wmapro"}

func validateAudio(a *v1alpha1.AudioSpec, bad func(string, ...any)) {
	if a.WhenNoMatch != v1alpha1.NoMatchKeepAll && a.WhenNoMatch != v1alpha1.NoMatchFail {
		bad("spec.audio.whenNoMatch: must be KeepAll or Fail")
	}
	if a.ConvertLossless != nil {
		validateAudioEncode("spec.audio.convertLossless", a.ConvertLossless, bad)
	}
	if s := a.AddStereo; s != nil {
		const field = "spec.audio.addStereo"
		if !slices.Contains([]string{"aac", "opus", "ac3", "eac3"}, s.Codec) {
			bad(field + ".codec: must be aac, opus, ac3 or eac3")
		}
		if !bitrateRE.MatchString(s.Bitrate) {
			bad(field + ".bitrate: must look like 160k")
		}
	}
	if l := a.ConvertLossy; l != nil {
		const field = "spec.audio.convertLossy"
		validateAudioEncode(field, &l.AudioEncodeSpec, bad)
		if l.Codec == "flac" {
			bad(field + ".codec: flac makes files larger without sounding better")
		}
		if len(l.From) == 0 || len(l.From) > 16 {
			bad(field + ".from: must have 1 to 16 codecs")
		}
		for _, c := range l.From {
			if !slices.Contains(lossyCodecs, c) {
				bad(field+".from: unknown lossy codec %q", c)
			}
		}
	}
}

func validateAudioEncode(field string, e *v1alpha1.AudioEncodeSpec, bad func(string, ...any)) {
	if !slices.Contains([]string{"aac", "opus", "ac3", "eac3", "flac"}, e.Codec) {
		bad(field + ".codec: must be aac, opus, ac3, eac3 or flac")
	}
	for name, rate := range map[string]string{"bitrate": e.Bitrate, "surroundBitrate": e.SurroundBitrate} {
		if rate != "" && !bitrateRE.MatchString(rate) {
			bad("%s.%s: must look like 192k", field, name)
		}
	}
	if (e.Codec == "flac") != (e.Bitrate == "") {
		bad(field + ".bitrate: is required, except for flac, which has none")
	}
	if e.SurroundBitrate != "" && (e.Codec == "flac" || e.MaxChannels == 2) {
		bad(field + ".surroundBitrate: has no effect with flac or maxChannels 2")
	}
	if e.MaxChannels != 0 && e.MaxChannels != 2 && e.MaxChannels != 6 {
		bad(field + ".maxChannels: must be 2 or 6")
	}
}
