package profile

import "github.com/Toastyice/ffkube/api/v1alpha1"

// validateCopy refuses everything that needs a new video.
func validateCopy(s *v1alpha1.TranscodeProfileSpec, bad func(string, ...any)) {
	const why = "is not allowed with video.copy, which does not change the video"
	v := &s.Video
	for _, field := range []struct {
		name string
		set  bool
	}{
		{"video.maxWidth", v.MaxWidth != 0},
		{"video.blackBars", v.BlackBars != ""},
		{"video.denoise", v.Denoise != ""},
		{"video.hdr", v.HDR != ""},
		{"video.interlaced", v.Interlaced != ""},
		{"video.deinterlace", v.Deinterlace != nil},
		{"verify.vmaf", s.Verify.VMAF != nil},
		{"verify.minSavingPercent", s.Verify.MinSavingPercent != 0},
		{"skip", len(s.Skip) > 0},
	} {
		if field.set {
			bad("spec.%s: %s", field.name, why)
		}
	}
}
