package profile

import "github.com/Toastyice/ffkube/api/v1alpha1"

func validateProRes(s *v1alpha1.TranscodeProfileSpec, bad func(string, ...any)) {
	switch s.Video.ProRes.Profile {
	case v1alpha1.ProResProxy, v1alpha1.ProResLT, v1alpha1.ProResStandard, v1alpha1.ProResHQ:
	default:
		bad("spec.video.prores.profile: must be Proxy, LT, Standard or HQ")
	}
	if s.Container == v1alpha1.ContainerMP4 {
		bad("spec.container: video.prores needs mov or mkv")
	}
	if s.Resources.Scratch == nil {
		bad("spec.resources.scratch: is required with video.prores, because the results can be many times larger than the source")
	}
}
