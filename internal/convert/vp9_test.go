package convert

import (
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Toastyice/ffkube/api/v1alpha1"
)

// vp9 changes a profile to the VP9 encoder, with its fastest speed.
func vp9(s *v1alpha1.TranscodeProfileSpec) {
	s.Video.X265, s.Video.SVTAV1 = nil, nil
	s.Video.VP9 = &v1alpha1.VP9Spec{Speed: 4, CRF: []v1alpha1.CRFRule{{Value: 30}}}
}

// with returns a script that runs ffmpeg with another value for one option.
func with(option, value string) string {
	return `a=("$@"); for i in "${!a[@]}"; do [ "${a[i]}" = ` + option + ` ] && a[i+1]=` + value + `; done; exec ffmpeg "${a[@]}"`
}

// libvpx does not write its settings into the video, so each option must change
// the video. The settings that the plan chooses itself must not: they are there
// to save time and memory.
func TestVP9UsesTheOptions(t *testing.T) {
	t.Parallel()
	clip := filepath.Join(t.TempDir(), "noise.mkv")
	// 512 pixels are the least for two tiles.
	must(ffmpeg("-f", "lavfi", "-i", "testsrc2=s=512x288:r=24:d=1.25,eq=brightness=-0.2,noise=alls=8:allf=t", "-c:v", "libx264", "-preset", "ultrafast", clip))
	video := func(t *testing.T, change func(*v1alpha1.VP9Spec), script string) string {
		e := newEnv(t, clip, "c.mkv", "gameplay-h265")
		vp9(&e.req.Profile.Spec)
		if change != nil {
			change(e.req.Profile.Spec.Video.VP9)
		}
		if script != "" {
			e.fakeFFmpeg(script)
		}
		r := e.mustConvert()
		if len(r.Warnings) != 1 || !strings.Contains(r.Warnings[0], "no audio") {
			t.Errorf("warnings: %q", r.Warnings)
		}
		sum, err := exec.Command("ffmpeg", "-v", "error", "-i", e.out(r.Output), "-map", "0:v", "-c", "copy", "-f", "md5", "-").Output()
		must(err)
		return string(sum)
	}
	const unchanged = "nothing set"
	options := []struct {
		name   string
		change func(*v1alpha1.VP9Spec)
		script string // replaces a setting of the plan
		same   string // the option with the same video, if any
	}{
		{unchanged, nil, "", ""},
		{"speed", func(x *v1alpha1.VP9Spec) { x.Speed = 3 }, "", ""},
		{"crf", func(x *v1alpha1.VP9Spec) { x.CRF[0].Value = 63 }, "", ""},
		{"film", func(x *v1alpha1.VP9Spec) { x.TuneContent = v1alpha1.VP9TuneContentFilm }, "", ""},
		{"aq by variance", func(x *v1alpha1.VP9Spec) { x.AQMode = v1alpha1.VP9AQVariance }, "", ""},
		{"aq by complexity", func(x *v1alpha1.VP9Spec) { x.AQMode = v1alpha1.VP9AQComplexity }, "", ""},
		{"a little sharper", func(x *v1alpha1.VP9Spec) { x.Sharpness = 1 }, "", ""},
		{"sharpest", func(x *v1alpha1.VP9Spec) { x.Sharpness = 7 }, "", ""},
		{"keyframes", func(x *v1alpha1.VP9Spec) { x.KeyframeSeconds = 1 }, "", ""},

		// If this one changes the video, a new libvpx uses the look-ahead in one
		// pass, and the plan should no longer turn it off.
		{"with the look-ahead", nil, with("-lag-in-frames", "25"), unchanged},
		{"with more tiles than allowed", nil, with("-tile-columns", "6"), unchanged},
		{"with one tile", nil, with("-tile-columns", "0"), ""},
		{"with a bitrate", nil, with("-b:0", "100k"), ""},
	}
	sums := make([]string, len(options))
	t.Run("encode", func(t *testing.T) { // ends when all have ended
		for i, tc := range options {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				sums[i] = video(t, tc.change, tc.script)
			})
		}
	})
	for i, sum := range sums {
		same := ""
		if first := slices.Index(sums, sum); first < i {
			same = options[first].name
		}
		if same != options[i].same {
			t.Errorf("%q gives the same video as %q, want %q", options[i].name, same, options[i].same)
		}
	}
}

func TestVP9Converts(t *testing.T) {
	t.Parallel()
	const (
		pattern = "testsrc2=s=640x360:r=24:d=2"
		tv      = "testsrc2=s=720x576:r=50:d=4,interlace=scan=tff"
	)
	for _, tc := range []struct {
		name, source, pixels, want string
		change                     func(*v1alpha1.TranscodeProfileSpec)
	}{
		{"mkv", pattern, "yuv420p", "vp9/640x360/yuv420p", nil},
		{"10 bits", pattern, "yuv420p", "vp9/640x360/yuv420p10le", func(s *v1alpha1.TranscodeProfileSpec) { s.Video.PixelFormat = "yuv420p10le" }},
		{"mp4", pattern, "yuv420p", "vp9/640x360/yuv420p", mp4},
		{"10 bits in mp4", pattern, "yuv420p", "vp9/640x360/yuv420p10le", func(s *v1alpha1.TranscodeProfileSpec) {
			mp4(s)
			s.Video.PixelFormat = "yuv420p10le"
		}},
		{"scaled", pattern, "yuv420p", "vp9/320x180/yuv420p", func(s *v1alpha1.TranscodeProfileSpec) { s.Video.MaxWidth = 320 }},
		{"odd size", "testsrc2=s=321x181:r=24:d=2", "yuv444p", "vp9/320x180/yuv420p", nil},
		{"full colour range", pattern + ",scale=out_range=pc", "yuvj420p", "vp9/640x360/yuv420p", nil},
		{"full colour range, 10 bits", pattern + ",scale=out_range=pc", "yuvj420p", "vp9/640x360/yuv420p10le", func(s *v1alpha1.TranscodeProfileSpec) {
			s.Video.PixelFormat = "yuv420p10le"
		}},
		{"interlaced", tv, "yuv420p", "vp9/720x576/yuv420p", func(s *v1alpha1.TranscodeProfileSpec) {
			s.Video.Interlaced = v1alpha1.InterlacedDeinterlace
			s.Video.Deinterlace = &v1alpha1.DeinterlaceSpec{Filter: v1alpha1.DeinterlaceBwdif, Output: v1alpha1.DeinterlaceDoubleRate}
			s.Video.VP9.KeyframeSeconds = 2
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t, animeClip, "c.mkv", "gameplay-h265")
			flags := "0"
			if tc.source == tv {
				flags = "+ilme+ildct"
			}
			must(ffmpeg("-f", "lavfi", "-i", tc.source, "-pix_fmt", tc.pixels, "-c:v", "libx264", "-preset", "ultrafast", "-crf", "10", "-flags", flags, e.src()))
			vp9(&e.req.Profile.Spec)
			if tc.change != nil {
				tc.change(&e.req.Profile.Spec)
			}
			e.req.Profile.Spec.Verify.VMAF = &v1alpha1.VMAFSpec{EveryNthFrame: 5}
			var encoded int32
			e.conv.Progress = func(p Progress) {
				if p.Stage == StageEncoding {
					encoded = p.Percent
				}
			}
			r := e.mustConvert()
			e.published(r.Output)
			out := e.out(r.Output)
			if got := e.streams(out); got != tc.want {
				t.Errorf("got %s, want %s", got, tc.want)
			}
			if r.VMAF == nil || r.VMAF.Mean < 85 {
				t.Errorf("score %+v", r.VMAF)
			}
			if len(r.Warnings) != 1 || !strings.Contains(r.Warnings[0], "no audio") {
				t.Errorf("warnings: %q", r.Warnings)
			}
			if got := probe(t, out, "stream=color_range"); (tc.pixels == "yuvj420p") != (got == "pc") {
				t.Errorf("colour range %q", got)
			}
			// 10 bits need profile 2, which fewer devices play than profile 0.
			profile := "Profile 0"
			if e.req.Profile.Spec.Video.PixelFormat == "yuv420p10le" {
				profile = "Profile 2"
			}
			if got := probe(t, out, "stream=profile"); got != profile {
				t.Errorf("got %s, want %s", got, profile)
			}
			if got := probe(t, out, "stream=codec_tag_string"); e.req.Profile.Spec.Container == v1alpha1.ContainerMP4 && got != "vp09" {
				t.Errorf("video tag: %q", got)
			}
			// The encoder may hide frames that are never shown inside others. Both
			// the progress and the check of the result count frames.
			frames, keyframes := int64(48), 1
			if tc.source == tv { // keyframes count in frames, and there are twice as many
				frames, keyframes = 200, 2
			}
			if got := strings.Count(probe(t, out, "packet=flags"), "K"); r.Frames != frames || got != keyframes || encoded != 100 {
				t.Errorf("%d frames, %d keyframes, progress %d%%, want %d, %d and 100%%", r.Frames, got, encoded, frames, keyframes)
			}
		})
	}
}

// A VP9 file is encoded again only if that saves enough.
func TestVP9KeepsTheOriginalVideo(t *testing.T) {
	t.Parallel()
	for _, container := range []v1alpha1.Container{v1alpha1.ContainerMKV, v1alpha1.ContainerMP4} {
		e := newEnv(t, animeClip, "c.mkv", "gameplay-h265")
		must(ffmpeg("-i", hevcClip, "-c:v", "libvpx-vp9", "-cpu-used", "4", "-crf", "60", "-b:v", "0", "-c:a", "copy", e.src()))
		vp9(&e.req.Profile.Spec)
		e.req.Profile.Spec.Container = container
		e.req.Profile.Spec.Video.VP9.CRF[0].Value = 5
		e.req.Profile.Spec.Verify.MinSavingPercent = 5
		r := e.mustConvert()
		if got := e.streams(e.out(r.Output)); !r.VideoKept || !strings.HasPrefix(got, "vp9/") {
			t.Errorf("%s: kept %v, %s", container, r.VideoKept, got)
		}
	}
}
