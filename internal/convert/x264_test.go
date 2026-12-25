package convert

import (
	"bytes"
	"errors"
	"math"
	"os"
	"strings"
	"testing"

	"github.com/Toastyice/ffkube/api/v1alpha1"
	"github.com/Toastyice/ffkube/internal/media"
	"github.com/Toastyice/ffkube/internal/plan"
	"github.com/Toastyice/ffkube/internal/profile"
)

// profileIsValid guards against a test of something that no profile may have.
func profileIsValid(e *env) error { return profile.Prepare(e.req.Profile.Spec.DeepCopy()) }

// h264 changes a profile to x264 with 8 bits and a fast preset.
func h264(s *v1alpha1.TranscodeProfileSpec) {
	s.Video.X265 = nil
	s.Video.PixelFormat = "yuv420p"
	s.Video.X264 = &v1alpha1.X264Spec{Preset: "ultrafast", CRF: []v1alpha1.CRFRule{{Value: 23}}}
}

// x264Settings returns what x264 wrote into the video about itself.
func x264Settings(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	_, used, found := bytes.Cut(data, []byte("x264 - core "))
	if !found {
		t.Fatal("x264 did not write its settings into the video")
	}
	_, used, _ = bytes.Cut(used, []byte("options: "))
	used, _, _ = bytes.Cut(used, []byte{0})
	return " " + string(used) + " "
}

// ffmpeg accepts unknown x264 options with only a message, and x264 silently
// changes some values. But x264 writes what it really used into the video.
func TestX264UsesTheOptions(t *testing.T) {
	t.Parallel()
	const high, main, baseline = "High", "Main", "Constrained Baseline"
	for _, tc := range []struct {
		name    string
		x264    v1alpha1.X264Spec
		want    string
		profile string
		level   string // as ffprobe prints it; empty if the encoder chooses
	}{
		{"nothing set", v1alpha1.X264Spec{Preset: "medium"},
			"cabac=1 ref=3 deblock=1:0:0 subme=7 psy_rd=1.00:0.00 bframes=3 keyint=250 crf=30.0 aq=1:1.00 threads=3", high, ""},
		{"everything", v1alpha1.X264Spec{Preset: "slow", Tune: "film", Profile: "main", Level: "3.1", AQMode: v1alpha1.X264AQAutoVarianceDark, AQStrength: "0.7",
			PsyRd: &v1alpha1.X264PsyRd{RD: "1.2", Trellis: "0.3"}, Deblock: &v1alpha1.X264Deblock{Alpha: -1, Beta: -2}, BFrames: new(int32(7)), Refs: 4, KeyframeSeconds: 2},
			"aq=3:0.70 psy_rd=1.20:0.30 deblock=1:-1:-2 bframes=7 ref=4 keyint=48 subme=8 8x8dct=0 threads=3", main, "31"},
		{"highest values", v1alpha1.X264Spec{Preset: "fast", AQMode: v1alpha1.X264AQVariance, AQStrength: "3",
			PsyRd: &v1alpha1.X264PsyRd{RD: "10", Trellis: "10.00"}, Deblock: &v1alpha1.X264Deblock{Alpha: 6, Beta: 6}, BFrames: new(int32(16)), Refs: 16, KeyframeSeconds: 60},
			"aq=1:3.00 psy_rd=10.00:10.00 deblock=1:6:6 bframes=16 ref=16 keyint=1440", high, ""},
		{"lowest values", v1alpha1.X264Spec{Preset: "fast", AQStrength: "0",
			PsyRd: &v1alpha1.X264PsyRd{RD: "0", Trellis: "0"}, Deblock: &v1alpha1.X264Deblock{Alpha: -6, Beta: -6}, BFrames: new(int32(0)), Refs: 1, KeyframeSeconds: 1},
			"aq=1:0.00 psy_rd=0.00:0.00 deblock=1:-6:-6 bframes=0 ref=1 keyint=24", high, ""},

		{"preset ultrafast", v1alpha1.X264Spec{Preset: "ultrafast"}, "cabac=0 subme=0 aq=0 bframes=0", baseline, ""},
		{"preset placebo", v1alpha1.X264Spec{Preset: "placebo"}, "subme=11 ref=16 bframes=16", high, ""},
		{"tune film", v1alpha1.X264Spec{Preset: "medium", Tune: "film"}, "deblock=1:-1:-1 psy_rd=1.00:0.15", high, ""},
		{"tune animation", v1alpha1.X264Spec{Preset: "medium", Tune: "animation"}, "deblock=1:1:1 psy_rd=0.40:0.00 bframes=5", high, ""},
		{"tune grain", v1alpha1.X264Spec{Preset: "medium", Tune: "grain"}, "deblock=1:-2:-2 aq=1:0.50", high, ""},
		{"tune stillimage", v1alpha1.X264Spec{Preset: "medium", Tune: "stillimage"}, "psy_rd=2.00:0.70 aq=1:1.20", high, ""},
		{"tune psnr", v1alpha1.X264Spec{Preset: "medium", Tune: "psnr"}, "psy=0 aq=1:0.00", high, ""},
		{"tune ssim", v1alpha1.X264Spec{Preset: "medium", Tune: "ssim"}, "psy=0 aq=2:1.00", high, ""},
		{"tune fastdecode", v1alpha1.X264Spec{Preset: "medium", Tune: "fastdecode"}, "cabac=0 deblock=0:0:0", high, ""},

		{"profile baseline", v1alpha1.X264Spec{Preset: "medium", Profile: "baseline"}, "cabac=0 bframes=0 8x8dct=0", baseline, ""},
		{"profile main", v1alpha1.X264Spec{Preset: "medium", Profile: "main"}, "cabac=1 bframes=3 8x8dct=0", main, ""},
		{"no bframes with baseline", v1alpha1.X264Spec{Preset: "medium", Profile: "baseline", BFrames: new(int32(0))}, "bframes=0", baseline, ""},
		{"lowest level", v1alpha1.X264Spec{Preset: "medium", Level: "3.0"}, "ref=3", high, "30"},
		{"highest level", v1alpha1.X264Spec{Preset: "medium", Level: "4.2", Refs: 16}, "ref=16", high, "42"},

		{"aq where the preset turns it off", v1alpha1.X264Spec{Preset: "ultrafast", AQMode: v1alpha1.X264AQVariance}, "aq=1:1.00", baseline, ""},
		{"aq where the tune turns it off", v1alpha1.X264Spec{Preset: "medium", Tune: "psnr", AQMode: v1alpha1.X264AQAutoVariance}, "aq=2:1.00", high, ""},
		{"aq with a strength where the tune turns it off", v1alpha1.X264Spec{Preset: "medium", Tune: "psnr", AQMode: v1alpha1.X264AQVariance, AQStrength: "0.5"}, "aq=1:0.50", high, ""},
		{"only a strength", v1alpha1.X264Spec{Preset: "superfast", AQStrength: "0.55"}, "aq=1:0.55", high, ""},
		{"psyRd instead of that of the tune", v1alpha1.X264Spec{Preset: "medium", Tune: "grain", PsyRd: &v1alpha1.X264PsyRd{RD: "0.8", Trellis: "0"}}, "psy_rd=0.80:0.00", high, ""},
		{"deblock where the preset turns it off", v1alpha1.X264Spec{Preset: "ultrafast", Deblock: &v1alpha1.X264Deblock{Alpha: -2, Beta: 3}}, "deblock=1:-2:3", baseline, ""},
		{"deblock where the tune turns it off", v1alpha1.X264Spec{Preset: "medium", Tune: "fastdecode", Deblock: &v1alpha1.X264Deblock{Alpha: 0, Beta: 0}}, "deblock=1:0:0", high, ""},
		{"bframes where the preset has none", v1alpha1.X264Spec{Preset: "ultrafast", BFrames: new(int32(3))}, "bframes=3", main, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t, animeClip, "ep.mkv", "anime-h265")
			h264(&e.req.Profile.Spec)
			tc.x264.CRF = []v1alpha1.CRFRule{{Value: 30}}
			e.req.Profile.Spec.Video.X264 = &tc.x264
			if err := profileIsValid(e); err != nil {
				t.Fatalf("the test uses a profile that is refused: %v", err)
			}
			r := e.mustConvert()
			if len(r.Warnings) > 0 {
				t.Errorf("warnings: %q", r.Warnings)
			}
			out := e.out("ep.mkv")
			used := x264Settings(t, out)
			for _, want := range strings.Fields(tc.want + " crf=30.0") {
				if !strings.Contains(used, " "+want+" ") {
					t.Errorf("%s is missing in %q", want, used)
				}
			}
			if got, _, _ := strings.Cut(probe(t, out, "stream=profile"), "\n"); got != tc.profile {
				t.Errorf("profile %q, want %q", got, tc.profile)
			}
			if got, _, _ := strings.Cut(probe(t, out, "stream=level"), "\n"); tc.level != "" && got != tc.level {
				t.Errorf("level %q, want %q", got, tc.level)
			}
		})
	}
}

func TestX264Converts(t *testing.T) {
	t.Parallel()
	const (
		pattern = "testsrc2=s=640x360:r=24:d=2"
		tv      = "testsrc2=s=720x576:r=50:d=4,interlace=scan=tff"
	)
	for _, tc := range []struct {
		name, source, pixels, want string
		change                     func(*v1alpha1.TranscodeProfileSpec)
	}{
		{"mkv", pattern, "yuv420p", "h264/640x360/yuv420p", nil},
		{"10 bits", pattern, "yuv420p", "h264/640x360/yuv420p10le", func(s *v1alpha1.TranscodeProfileSpec) { s.Video.PixelFormat = "yuv420p10le" }},
		{"mp4", pattern, "yuv420p", "h264/640x360/yuv420p", mp4},
		{"10 bits in mp4", pattern, "yuv420p10le", "h264/640x360/yuv420p10le", func(s *v1alpha1.TranscodeProfileSpec) {
			mp4(s)
			s.Video.PixelFormat = "yuv420p10le"
		}},
		{"scaled", pattern, "yuv420p", "h264/320x180/yuv420p", func(s *v1alpha1.TranscodeProfileSpec) { s.Video.MaxWidth = 320 }},
		{"odd size", "testsrc2=s=321x181:r=24:d=2", "yuv444p", "h264/320x180/yuv420p", nil},
		{"full colour range", pattern + ",scale=out_range=pc", "yuvj420p", "h264/640x360/yuvj420p", nil},
		{"full colour range, 10 bits", pattern + ",scale=out_range=pc", "yuvj420p", "h264/640x360/yuv420p10le", func(s *v1alpha1.TranscodeProfileSpec) { s.Video.PixelFormat = "yuv420p10le" }},
		{"old device", pattern, "yuv420p", "h264/640x360/yuv420p", func(s *v1alpha1.TranscodeProfileSpec) {
			mp4(s)
			s.Video.X264.Profile, s.Video.X264.Level = "baseline", "3.0"
		}},
		{"interlaced", tv, "yuv420p", "h264/720x576/yuv420p", func(s *v1alpha1.TranscodeProfileSpec) {
			s.Video.Interlaced = v1alpha1.InterlacedDeinterlace
			s.Video.Deinterlace = &v1alpha1.DeinterlaceSpec{Filter: v1alpha1.DeinterlaceBwdif, Output: v1alpha1.DeinterlaceDoubleRate}
			s.Video.X264.KeyframeSeconds = 2
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t, animeClip, "c.mkv", "gameplay-h265")
			flags := "0"
			if tc.source == tv {
				flags = "+ilme+ildct"
			}
			must(ffmpeg("-f", "lavfi", "-i", tc.source, "-pix_fmt", tc.pixels, "-c:v", "libx265", "-preset", "ultrafast", "-crf", "10",
				"-x265-params", "log-level=error:pools=1", "-flags", flags, e.src()))
			h264(&e.req.Profile.Spec)
			if tc.change != nil {
				tc.change(&e.req.Profile.Spec)
			}
			e.req.Profile.Spec.Verify.VMAF = &v1alpha1.VMAFSpec{EveryNthFrame: 5}
			if err := profileIsValid(e); err != nil {
				t.Fatalf("the test uses a profile that is refused: %v", err)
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
			// Every frame can be decoded again.
			if err := ffmpeg("-xerror", "-i", out, "-f", "null", "-"); err != nil {
				t.Error(err)
			}
			if e.req.Profile.Spec.Container == v1alpha1.ContainerMP4 {
				if got := probe(t, out, "stream=codec_tag_string"); got != "avc1" {
					t.Errorf("video tag: %q", got)
				}
			}
			if tc.source == tv { // keyframes count in frames, and there are twice as many
				if got := x264Settings(t, out); r.Frames != 200 || !strings.Contains(got, " keyint=100 ") {
					t.Errorf("%d frames, settings %q", r.Frames, got)
				}
			}
		})
	}
}

// With a level, a video gets only as many refs as a device of that level can
// hold, and one that the device could not play at all stays where it is.
func TestX264Level(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, source string
		refs         int32
		want         string // empty if refused
	}{
		{"refs of the profile", "testsrc2=s=854x480:r=24:d=1", 16, "ref=5"},
		{"refs of the preset", "testsrc2=s=854x480:r=24:d=1", 0, "ref=5"},
		{"too many pictures per second", "testsrc2=s=854x480:r=30:d=1", 0, ""},
		{"too large", "testsrc2=s=864x496:r=24:d=1", 0, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t, animeClip, "c.mkv", "gameplay-h265")
			must(ffmpeg("-f", "lavfi", "-i", tc.source, "-c:v", "libx264", "-preset", "ultrafast", e.src()))
			h264(&e.req.Profile.Spec)
			x := e.req.Profile.Spec.Video.X264
			x.Preset, x.Level, x.Refs = "veryslow", "3.0", tc.refs
			e.req.Profile.Spec.Verify.MinSavingPercent = 0
			if tc.want == "" {
				if _, err := e.convert(); !errors.Is(err, plan.ErrUnsupported) || !strings.Contains(err.Error(), "level 3.0") {
					t.Errorf("got %v", err)
				}
				e.untouched()
				return
			}
			r := e.mustConvert()
			// x264 prints a message if the video does not fit the level.
			if len(r.Warnings) != 1 || !strings.Contains(r.Warnings[0], "no audio") {
				t.Errorf("warnings: %q", r.Warnings)
			}
			out := e.out(r.Output)
			if got := x264Settings(t, out); !strings.Contains(got, " "+tc.want+" ") {
				t.Errorf("%s is missing in %q", tc.want, got)
			}
			if got := probe(t, out, "stream=level"); got != "30" {
				t.Errorf("level %q", got)
			}
		})
	}
}

// An H.264 file is encoded again only if that saves enough.
func TestX264KeepsTheOriginalVideo(t *testing.T) {
	t.Parallel()
	for _, container := range []v1alpha1.Container{v1alpha1.ContainerMKV, v1alpha1.ContainerMP4} {
		e := newEnv(t, animeClip, "c.mkv", "gameplay-h265")
		must(ffmpeg("-i", hevcClip, "-c:v", "libx264", "-preset", "ultrafast", "-crf", "45", "-c:a", "copy", e.src()))
		h264(&e.req.Profile.Spec)
		e.req.Profile.Spec.Container = container
		e.req.Profile.Spec.Video.X264.CRF[0].Value = 1
		e.req.Profile.Spec.Verify.MinSavingPercent = 5
		r := e.mustConvert()
		if got := e.streams(e.out(r.Output)); !r.VideoKept || !strings.HasPrefix(got, "h264/") {
			t.Errorf("%s: kept %v, %s", container, r.VideoKept, got)
		}
	}
}

// x264 stores the data of HDR10 as well. Few devices show H.264 with 10 bits,
// but a player on a computer does.
func TestX264KeepsHDR10(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, file string
		container  v1alpha1.Container
	}{
		{"data in the header", "film.mkv", v1alpha1.ContainerMKV},
		{"data only in the frames", "film.ts", v1alpha1.ContainerMKV},
		{"as mp4", "film.mkv", v1alpha1.ContainerMP4},
		{"as mp4, from frames", "film.ts", v1alpha1.ContainerMP4},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			e := hdrEnv(t, tc.file, hdr10Tags, hdr10Data)
			h264(&e.req.Profile.Spec)
			e.req.Profile.Spec.Video.PixelFormat = "yuv420p10le"
			e.req.Profile.Spec.Container = tc.container
			if err := profileIsValid(e); err != nil {
				t.Fatalf("the test uses a profile that is refused: %v", err)
			}
			r := e.mustConvert()
			e.published("film." + string(tc.container))
			if len(r.Warnings) != 1 || !strings.Contains(r.Warnings[0], "no audio") {
				t.Errorf("warnings: %q", r.Warnings)
			}
			info, err := e.conv.prober().Probe(t.Context(), e.out(r.Output))
			if err != nil {
				t.Fatal(err)
			}
			v := info.OfType("video")[0]
			content, average := v.LightLevel()
			display := v.MasteringDisplay()
			if v.Codec != "h264" || v.HDR() != media.HDR10 || v.Primaries != "bt2020" || content != 1000 || average != 400 || display == nil {
				t.Fatalf("got %s, %s, %s, light level %d/%d, display %v", v.Codec, v.HDR(), v.Primaries, content, average, display)
			}
			if math.Abs(display[0]-0.68) > 0.0001 || display[9] != 1000 {
				t.Errorf("display %v", display)
			}
		})
	}
}
