package profile

import (
	"reflect"
	"regexp"
	"slices"

	"github.com/Toastyice/ffkube/api/v1alpha1"
)

var skipBitrateRE = regexp.MustCompile(`^[1-9][0-9]{0,6}[kM]$`)

func validateSkip(rules []v1alpha1.SkipRule, bad func(string, ...any)) {
	if len(rules) > 10 {
		bad("spec.skip: at most 10 rules are allowed")
	}
	for i, r := range rules {
		if reflect.ValueOf(r).IsZero() {
			bad("spec.skip[%d]: is empty and would match every file", i)
		}
		if empty(r.Codecs) || empty(r.PixelFormats) || empty(r.Containers) || empty(r.HDR) || empty(r.AudioCodecs) || empty(r.Audio) {
			bad("spec.skip[%d]: a list must not be empty", i)
		}
		if r.MaxSize != nil && r.MaxSize.Sign() <= 0 {
			bad("spec.skip[%d].maxSize: must be positive", i)
		}
		if r.MaxBitrate != "" && !skipBitrateRE.MatchString(r.MaxBitrate) {
			bad("spec.skip[%d].maxBitrate: must look like 4M or 1500k", i)
		}
		if r.MinWidth < 0 || r.MaxWidth < 0 {
			bad("spec.skip[%d]: minWidth and maxWidth must be positive", i)
		}
		if r.MaxWidth > 0 && r.MinWidth > r.MaxWidth {
			bad("spec.skip[%d]: minWidth must not be higher than maxWidth", i)
		}
		if r.MaxDuration != nil && r.MaxDuration.Duration <= 0 {
			bad("spec.skip[%d].maxDuration: must be positive", i)
		}
		for _, c := range r.Containers {
			if !c.AudioOnly() && !slices.Contains([]v1alpha1.Container{v1alpha1.ContainerMKV, v1alpha1.ContainerMP4, v1alpha1.ContainerMOV}, c) {
				bad("spec.skip[%d].containers: must be mkv, mp4, mov, opus, m4a, mp3 or flac", i)
			}
		}
		for _, h := range r.HDR {
			if !slices.Contains([]v1alpha1.HDRFormat{v1alpha1.HDRFormatHDR10, v1alpha1.HDRFormatHDR10Plus, v1alpha1.HDRFormatHLG, v1alpha1.HDRFormatDolbyVision}, h) {
				bad("spec.skip[%d].hdr: must be HDR10, HDR10Plus, HLG or DolbyVision", i)
			}
		}
		for _, a := range r.Audio {
			if a != v1alpha1.SpatialAtmos && a != v1alpha1.SpatialDTSX {
				bad("spec.skip[%d].audio: must be Atmos or DTSX", i)
			}
		}
	}
}

// empty is true for "codecs: []", but not if the field is missing.
func empty[T any](list []T) bool { return list != nil && len(list) == 0 }
