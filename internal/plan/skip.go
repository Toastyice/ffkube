package plan

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Toastyice/ffkube/api/v1alpha1"
	"github.com/Toastyice/ffkube/internal/media"
)

// NeedsPictures reports whether the plan depends on what CountFields finds. That
// takes some seconds, so it is false if another rule moves the file anyway.
func NeedsPictures(info *media.Info, video media.Stream, spec *v1alpha1.TranscodeProfileSpec) bool {
	needs := ChecksPictures(&spec.Video)
	for i := range spec.Skip {
		r := &spec.Skip[i]
		if _, ok := skipFacts(r, info, video); ok {
			if r.Interlaced == nil {
				return false
			}
			needs = true
		}
	}
	return needs
}

// skipReason says why the file is moved unchanged, or is empty. Rules that need the
// pictures come last, because these are only counted if no other rule matches.
func skipReason(info *media.Info, video media.Stream, spec *v1alpha1.TranscodeProfileSpec) string {
	for _, pictures := range []bool{false, true} {
		for i := range spec.Skip {
			r := &spec.Skip[i]
			if (r.Interlaced != nil) != pictures {
				continue
			}
			facts, ok := skipFacts(r, info, video)
			if !ok {
				continue
			}
			if pictures {
				if scanOf(video).interlaced != *r.Interlaced {
					continue
				}
				facts = append(facts, map[bool]string{true: "interlaced", false: "not interlaced"}[*r.Interlaced])
			}
			return fmt.Sprintf("skip rule %d matches: %s", i+1, strings.Join(facts, ", "))
		}
	}
	return ""
}

// skipFacts checks everything in a rule except for interlaced. The facts say what
// matched, for people.
func skipFacts(r *v1alpha1.SkipRule, info *media.Info, video media.Stream) (facts []string, ok bool) {
	ok = true
	check := func(set, matches bool, fact string) {
		if set {
			ok = ok && matches
			facts = append(facts, fact)
		}
	}
	check(len(r.Codecs) > 0, slices.Contains(r.Codecs, video.Codec), video.Codec)
	if r.MaxSize != nil {
		check(true, info.Size < r.MaxSize.Value(), "smaller than "+r.MaxSize.String())
	}
	bitrate := int64(0)
	if info.Duration > 0 {
		bitrate = int64(float64(info.Size) * 8 / info.Duration.Seconds())
	}
	check(r.MaxBitrate != "", bitrate > 0 && bitrate <= bitsPerSecond(r.MaxBitrate), fmt.Sprintf("%d kbit/s", bitrate/1000))
	width, _ := video.ShownSize()
	check(r.MinWidth > 0 || r.MaxWidth > 0, width >= int(r.MinWidth) && (r.MaxWidth == 0 || width <= int(r.MaxWidth)),
		fmt.Sprintf("%d pixels wide", width))
	if r.MaxDuration != nil {
		check(true, info.Duration > 0 && info.Duration <= r.MaxDuration.Duration, info.Duration.Round(time.Second).String()+" long")
	}
	check(len(r.PixelFormats) > 0, slices.Contains(r.PixelFormats, video.PixelFormat), video.PixelFormat)
	check(len(r.Containers) > 0, slices.Contains(r.Containers, v1alpha1.Container(info.Container)), "in "+info.Container)
	check(len(r.HDR) > 0, slices.Contains(r.HDR, hdrFormats[video.HDR()]), video.HDR())

	audio := info.OfType("audio")
	check(len(r.AudioCodecs) > 0, !slices.ContainsFunc(audio, func(s media.Stream) bool {
		return !slices.Contains(r.AudioCodecs, skipAudioCodec(s))
	}), "all audio in a listed codec")
	if len(r.Audio) > 0 {
		i := slices.IndexFunc(audio, func(s media.Stream) bool { return slices.Contains(r.Audio, spatialAudio(s)) })
		if i < 0 {
			return nil, false
		}
		check(true, true, audio[i].Profile)
	}
	return facts, ok
}

// hdrFormats has the names that Stream.HDR returns. Kinds that are missing here
// match no rule.
var hdrFormats = map[string]v1alpha1.HDRFormat{
	media.HDR10:    v1alpha1.HDRFormatHDR10,
	"HDR10+":       v1alpha1.HDRFormatHDR10Plus,
	"HLG":          v1alpha1.HDRFormatHLG,
	"Dolby Vision": v1alpha1.HDRFormatDolbyVision,
}

// bitsPerSecond reads a bitrate that the profile package has checked.
func bitsPerSecond(s string) int64 {
	unit := int64(1000)
	if strings.HasSuffix(s, "M") {
		unit = 1000 * 1000
	}
	n, _ := strconv.ParseInt(strings.TrimRight(s, "kM"), 10, 64)
	return n * unit
}

// skipAudioCodec is the name of ffprobe, except where it hides what matters: DTS-HD MA
// is lossless and large, but ffprobe calls it dts too.
func skipAudioCodec(s media.Stream) string {
	switch {
	case strings.HasPrefix(s.Codec, "pcm_"):
		return "pcm"
	case s.Codec == "dts" && Lossless(s):
		return "dts-hd"
	}
	return s.Codec
}

// spatialAudio looks for the names that ffprobe adds to the profile, such as
// "Dolby TrueHD + Dolby Atmos" and "DTS-HD MA + DTS:X IMAX".
func spatialAudio(s media.Stream) v1alpha1.SpatialAudio {
	switch {
	case strings.Contains(s.Profile, "Dolby Atmos"):
		return v1alpha1.SpatialAtmos
	case strings.Contains(s.Profile, "DTS:X"):
		return v1alpha1.SpatialDTSX
	}
	return ""
}
