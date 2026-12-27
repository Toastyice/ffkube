package profile

import "github.com/Toastyice/ffkube/api/v1alpha1"

// validateFFV1 refuses what would change a pixel, and containers without FFV1.
func validateFFV1(s *v1alpha1.TranscodeProfileSpec, bad func(string, ...any)) {
	const why = "is not allowed with video.ffv1, which keeps every pixel"
	if s.Video.MaxWidth != 0 {
		bad("spec.video.maxWidth: " + why)
	}
	if s.Video.BlackBars == v1alpha1.BlackBarsCrop {
		bad("spec.video.blackBars: Crop " + why)
	}
	if s.Video.Denoise != "" {
		bad("spec.video.denoise: " + why)
	}
	if s.Video.HDR == v1alpha1.HDRToneMap {
		bad("spec.video.hdr: ToneMap " + why)
	}
	if s.Video.Interlaced != v1alpha1.InterlacedIgnore {
		bad("spec.video.interlaced: other than Ignore " + why)
	}
	if s.Video.Deinterlace != nil {
		bad("spec.video.deinterlace: " + why)
	}
	if s.Verify.VMAF != nil {
		bad("spec.verify.vmaf: " + why)
	}
	if s.Container != v1alpha1.ContainerMKV {
		bad("spec.container: video.ffv1 needs mkv")
	}
	if s.Resources.Scratch == nil {
		bad("spec.resources.scratch: is required with video.ffv1, because the results can be many times larger than the source")
	}
}
