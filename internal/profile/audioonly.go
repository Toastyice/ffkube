package profile

import (
	"reflect"
	"slices"

	"github.com/Toastyice/ffkube/api/v1alpha1"
)

// validateAudioOnly refuses what has no meaning for a file with one audio track.
func validateAudioOnly(s *v1alpha1.TranscodeProfileSpec, bad func(string, ...any)) {
	const why = "is not allowed with the containers opus, m4a, mp3 and flac, which are for files with only audio"
	for _, field := range []struct {
		name string
		set  bool
	}{
		{"video", !reflect.ValueOf(s.Video).IsZero()},
		{"audio.addStereo", s.Audio.AddStereo != nil},
		{"audio.defaultLanguages", len(s.Audio.DefaultLanguages) > 0},
		{"subtitles", len(s.Subtitles.KeepLanguages) > 0 || len(s.Subtitles.DefaultLanguages) > 0 || s.Subtitles.WhenUnsupported != ""},
		{"attachments", s.Attachments != ""},
		{"verify.vmaf", s.Verify.VMAF != nil},
		{"verify.minSavingPercent", s.Verify.MinSavingPercent != 0},
		{"skip", slices.ContainsFunc(s.Skip, asksAboutVideo)},
	} {
		if field.set {
			bad("spec.%s: %s", field.name, why)
		}
	}
	for name, e := range map[string]*v1alpha1.AudioEncodeSpec{"convertLossless": s.Audio.ConvertLossless, "convertLossy": lossyRule(&s.Audio)} {
		if e != nil && e.Codec != s.Container.AudioCodec() {
			bad("spec.audio.%s.codec: must be %s in container %s", name, s.Container.AudioCodec(), s.Container)
		}
	}
}

func asksAboutVideo(r v1alpha1.SkipRule) bool {
	return len(r.Codecs) > 0 || r.MinWidth != 0 || r.MaxWidth != 0 || len(r.PixelFormats) > 0 || len(r.HDR) > 0 || r.Interlaced != nil
}
