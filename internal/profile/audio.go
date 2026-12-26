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
	if !slices.Contains([]string{"aac", "opus", "ac3", "eac3", "flac", "pcm"}, e.Codec) {
		bad(field + ".codec: must be aac, opus, ac3, eac3, flac or pcm")
	}
	for name, rate := range map[string]string{"bitrate": e.Bitrate, "surroundBitrate": e.SurroundBitrate} {
		if rate != "" && !bitrateRE.MatchString(rate) {
			bad("%s.%s: must look like 192k", field, name)
		}
	}
	noBitrate := e.Codec == "flac" || e.Codec == "pcm"
	if noBitrate != (e.Bitrate == "") {
		bad(field + ".bitrate: is required, except for flac and pcm, which have none")
	}
	if e.SurroundBitrate != "" && (noBitrate || e.MaxChannels == 2) {
		bad(field + ".surroundBitrate: has no effect with flac, pcm or maxChannels 2")
	}
	if e.MaxChannels != 0 && e.MaxChannels != 2 && e.MaxChannels != 6 {
		bad(field + ".maxChannels: must be 2 or 6")
	}
}

// lossyRule returns what convertLossy makes of a track, or nil.
func lossyRule(a *v1alpha1.AudioSpec) *v1alpha1.AudioEncodeSpec {
	if a.ConvertLossy == nil {
		return nil
	}
	return &a.ConvertLossy.AudioEncodeSpec
}
