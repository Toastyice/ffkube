package plan

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/Toastyice/ffkube/api/v1alpha1"
	"github.com/Toastyice/ffkube/internal/media"
)

func h264Spec(t *testing.T) *v1alpha1.TranscodeProfileSpec {
	spec := load(t, "gameplay-h265")
	spec.Video.X265 = nil
	spec.Video.MaxWidth = 0
	spec.Video.X264 = &v1alpha1.X264Spec{Preset: "slow", CRF: []v1alpha1.CRFRule{{MinWidth: 1801, Value: 21}, {Value: 19}}}
	return spec
}

func TestX264Options(t *testing.T) {
	for _, tc := range []struct {
		name string
		set  func(*v1alpha1.X264Spec)
		want string // after the threads
		args string // after the pixel format
	}{
		{"nothing set", func(*v1alpha1.X264Spec) {}, "", ""},
		{"everything set", func(x *v1alpha1.X264Spec) {
			x.Tune, x.Profile, x.Level = "film", "main", "4.1"
			x.AQMode, x.AQStrength = v1alpha1.X264AQAutoVarianceDark, "0.8"
			x.PsyRd, x.Deblock = &v1alpha1.X264PsyRd{RD: "1.5", Trellis: "0.25"}, &v1alpha1.X264Deblock{Alpha: -1, Beta: 2}
			x.BFrames, x.Refs, x.KeyframeSeconds = new(int32(0)), 4, 5
		}, ":aq-mode=3:aq-strength=0.8:psy-rd=1.5,0.25:deblock=-1,2:bframes=0:ref=4", "-profile:v main -level:v 4.1 -g:v 120 "},
		{"aq off", func(x *v1alpha1.X264Spec) { x.AQMode = v1alpha1.X264AQDisabled }, ":aq-mode=0", ""},
	} {
		spec := h264Spec(t)
		tc.set(spec.Video.X264)
		v := video("hevc", 1920, 1080)
		v.AvgFrameRate = "24000/1001"
		p, err := Build(file(900*mib, v), spec, Options{Threads: 6})
		if err != nil {
			t.Fatal(err)
		}
		if got, want := arg(p, "-x264-params"), "threads=9"+tc.want; got != want {
			t.Errorf("%s: got %q, want %q", tc.name, got, want)
		}
		tune := ""
		if spec.Video.X264.Tune != "" {
			tune = "-tune " + spec.Video.X264.Tune + " "
		}
		want := "-preset slow " + tune + "-crf 21 -pix_fmt yuv420p " + tc.args + "-x264-params " + arg(p, "-x264-params")
		if v := p.Video(); v.Encoder != "libx264" || v.Codec != "h264" || strings.Join(v.Args, " ") != want {
			t.Errorf("%s: got %s %s %q, want %q", tc.name, v.Encoder, v.Codec, v.Args, want)
		}
	}
}

// x264 takes one and a half threads for each core, but would count the cores of
// the node.
func TestX264Threads(t *testing.T) {
	for threads, want := range map[int]string{0: "1", 1: "1", 2: "3", 3: "4", 6: "9", 32: "48"} {
		p, err := Build(file(900*mib, video("hevc", 1920, 1080)), h264Spec(t), Options{Threads: threads})
		if err != nil {
			t.Fatal(err)
		}
		if got := arg(p, "-x264-params"); got != "threads="+want {
			t.Errorf("%d threads: got %s, want %s", threads, got, want)
		}
	}
}

// A picture is counted in blocks of 16x16 pixels: 1920x1080 has 8160, 1280x720 has
// 3600 and 720x576 has 1620. Each level has a case that is exactly at its limits.
func TestX264Level(t *testing.T) {
	for _, tc := range []struct {
		name          string
		level         string
		width, height int
		rate          string
		refs          int32
		change        func(*v1alpha1.VideoSpec, *media.Stream)
		want          string // the refs; empty if refused
		reason        string
	}{
		{"no level", "", 3840, 2160, "120/1", 16, nil, "16", ""},
		{"no level, no refs", "", 3840, 2160, "120/1", 0, nil, "0", ""},
		{"largest picture of 3.0", "3.0", 720, 576, "25/1", 0, nil, "0", ""},
		{"too many blocks for 3.0", "3.0", 736, 576, "24/1", 0, nil, "", "too large"},
		{"too many pictures for 3.0", "3.0", 720, 576, "26/1", 0, nil, "", "26 pictures per second"},
		{"fewer blocks, same rate", "3.0", 720, 480, "30000/1001", 0, nil, "0", ""},
		{"720p in 3.1", "3.1", 1280, 720, "30/1", 8, nil, "5", "5 refs for level 3.1"},
		{"720p in 3.2", "3.2", 1280, 720, "60/1", 5, nil, "5", ""},
		{"720p at 61 in 3.2", "3.2", 1280, 720, "61/1", 0, nil, "", "61 pictures per second"},
		{"1080p in 4.0", "4.0", 1920, 1080, "30/1", 16, nil, "4", "4 refs for level 4.0"},
		{"1080p in 4.0 with few refs", "4.0", 1920, 1080, "30000/1001", 3, nil, "3", ""},
		{"1080p at 31 in 4.0", "4.0", 1920, 1080, "31/1", 0, nil, "", "31 pictures per second"},
		{"1080p at 60 in 4.1", "4.1", 1920, 1080, "60/1", 0, nil, "", "60 pictures per second"},
		{"1080p at 60 in 4.2", "4.2", 1920, 1080, "60/1", 16, nil, "4", "4 refs"},
		{"largest picture of 3.0, most refs", "3.0", 720, 576, "25/1", 16, nil, "5", "5 refs"},
		{"720p at 31 in 3.1", "3.1", 1280, 720, "31/1", 0, nil, "", "31 pictures per second"},
		{"too many blocks for 3.1", "3.1", 1296, 720, "24/1", 0, nil, "", "too large"},
		{"a little less than 720p in 3.1", "3.1", 1280, 672, "24/1", 16, nil, "5", "5 refs"},
		{"a little less than 720p in 3.2", "3.2", 1280, 672, "24/1", 16, nil, "6", "6 refs"},
		{"largest picture of 3.2", "3.2", 1280, 1024, "42/1", 16, nil, "4", "4 refs"},
		{"too many blocks for 3.2", "3.2", 1296, 1024, "24/1", 0, nil, "", "too large"},
		{"1080p at 30 in 4.1", "4.1", 1920, 1080, "30/1", 0, nil, "0", ""},
		{"1080p at 31 in 4.1", "4.1", 1920, 1080, "31/1", 0, nil, "", "31 pictures per second"},
		{"largest picture of 4.0", "4.0", 2048, 1024, "30/1", 5, nil, "4", "4 refs"},
		{"too many blocks for 4.0", "4.0", 2064, 1024, "24/1", 0, nil, "", "too large"},
		{"too many blocks for 4.1", "4.1", 2064, 1024, "24/1", 0, nil, "", "too large"},
		{"a little less than 1080p in 4.1", "4.1", 1920, 928, "24/1", 16, nil, "4", "4 refs"},
		{"a little less than 1080p in 4.2", "4.2", 1920, 928, "24/1", 16, nil, "5", "5 refs"},
		{"1080p at 64 in 4.2", "4.2", 1920, 1080, "64/1", 0, nil, "0", ""},
		{"1080p at 65 in 4.2", "4.2", 1920, 1080, "65/1", 0, nil, "", "65 pictures per second"},
		{"largest picture of 4.1", "4.1", 2048, 1024, "30/1", 5, nil, "4", "4 refs"},
		{"largest picture of 4.2", "4.2", 2048, 1088, "60/1", 16, nil, "4", "4 refs"},
		{"too many blocks for 4.2", "4.2", 2064, 1088, "24/1", 0, nil, "", "too large"},
		{"unknown rate counts as 25", "4.0", 1920, 1080, "0/0", 0, nil, "0", ""},
		{"4K in 4.2", "4.2", 3840, 2160, "24/1", 0, nil, "", "3840x2160 is too large"},
		{"4K scaled down", "4.1", 3840, 2160, "24/1", 6, func(s *v1alpha1.VideoSpec, _ *media.Stream) { s.MaxWidth = 1920 }, "4", "4 refs"},
		{"longest line of 4.0", "4.0", 4096, 256, "24/1", 0, nil, "0", ""},
		{"too long a line for 4.0", "4.0", 4112, 16, "24/1", 0, nil, "", "too large"},
		{"too high for 4.0", "4.0", 16, 4112, "24/1", 0, nil, "", "too large"},
		{"an odd size is cropped first", "3.0", 721, 577, "25/1", 0, nil, "0", ""},
		{"tv", "3.0", 720, 576, "25/1", 0, func(s *v1alpha1.VideoSpec, v *media.Stream) {
			s.Interlaced, v.Fields = v1alpha1.InterlacedDeinterlace, media.Fields{TopFirst: 100}
		}, "0", ""},
		{"tv at double rate", "3.0", 720, 576, "25/1", 0, func(s *v1alpha1.VideoSpec, v *media.Stream) {
			s.Interlaced, v.Fields = v1alpha1.InterlacedDeinterlace, media.Fields{TopFirst: 100}
			s.Deinterlace = &v1alpha1.DeinterlaceSpec{Filter: v1alpha1.DeinterlaceBwdif, Output: v1alpha1.DeinterlaceDoubleRate}
		}, "", "50 pictures per second"},
		{"tv at double rate in 3.1", "3.1", 720, 576, "25/1", 0, func(s *v1alpha1.VideoSpec, v *media.Stream) {
			s.Interlaced, v.Fields = v1alpha1.InterlacedDeinterlace, media.Fields{TopFirst: 100}
			s.Deinterlace = &v1alpha1.DeinterlaceSpec{Filter: v1alpha1.DeinterlaceBwdif, Output: v1alpha1.DeinterlaceDoubleRate}
		}, "0", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			spec := h264Spec(t)
			spec.Video.X264.Level, spec.Video.X264.Refs = tc.level, tc.refs
			v := video("hevc", tc.width, tc.height)
			v.AvgFrameRate = tc.rate
			if tc.change != nil {
				tc.change(&spec.Video, &v)
			}
			p, err := Build(file(900*mib, v), spec, Options{Threads: 2})
			if tc.want == "" {
				if !errors.Is(err, ErrUnsupported) || !strings.Contains(err.Error(), tc.reason) || !strings.Contains(err.Error(), "level "+tc.level) {
					t.Errorf("got %v, want a refusal with %q", err, tc.reason)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			want := "threads=3"
			if tc.want != "0" {
				want += ":ref=" + tc.want
			}
			if got := arg(p, "-x264-params"); got != want {
				t.Errorf("got %s, want %s", got, want)
			}
			if got := p.Video().Reason; strings.Contains(got, "refs") != (tc.reason != "") || !strings.Contains(got, tc.reason) {
				t.Errorf("reason %q, want %q in it", got, tc.reason)
			}
			if got := arg(p, "-level:v"); got != tc.level {
				t.Errorf("level %q", got)
			}
		})
	}
}

// The profile has seconds, but the encoder counts the frames of the result.
func TestX264KeyframeDistance(t *testing.T) {
	for _, tc := range []struct {
		rate   string
		output v1alpha1.DeinterlaceOutput
		want   string
	}{
		{"24000/1001", "", "48"},
		{"60/1", "", "120"},
		{"", "", "50"},
		{"30000/1001", v1alpha1.DeinterlaceSameRate, "60"},
		{"30000/1001", v1alpha1.DeinterlaceDoubleRate, "120"},
		{"30000/1001", v1alpha1.DeinterlaceRestoreFilm, "48"},
	} {
		spec := h264Spec(t)
		spec.Video.X264.KeyframeSeconds = 2
		v := video("mpeg2video", 720, 480)
		v.AvgFrameRate = tc.rate
		if tc.output != "" {
			spec.Video.Interlaced = v1alpha1.InterlacedDeinterlace
			spec.Video.Deinterlace = &v1alpha1.DeinterlaceSpec{Filter: v1alpha1.DeinterlaceBwdif, Output: tc.output}
			v.Fields = media.Fields{TopFirst: 100, RepeatedTop: 20, RepeatedBottom: 20}
		}
		p, err := Build(file(900*mib, v), spec, Options{})
		if err != nil {
			t.Fatal(err)
		}
		if got := arg(p, "-g:v"); got != tc.want {
			t.Errorf("%s %s: got %s, want %s", tc.rate, tc.output, got, tc.want)
		}
	}
	p, err := Build(file(900*mib, video("mpeg2video", 720, 480)), h264Spec(t), Options{})
	if err != nil || slices.Contains(p.Video().Args, "-g:v") {
		t.Errorf("without keyframeSeconds: %v, %v", p, err)
	}
}

// The size that the plan expects must be the one that the level was checked with.
func TestResultSize(t *testing.T) {
	for _, tc := range []struct {
		width, height, maxWidth int
		want                    size
		scaled                  bool
	}{
		{1920, 1080, 0, size{1920, 1080}, false},
		{1920, 1080, 1920, size{1920, 1080}, false},
		{3840, 2160, 1920, size{1920, 1080}, true},
		{2560, 1080, 1920, size{1920, 810}, true},
		{853, 480, 0, size{852, 480}, false},
		{321, 181, 0, size{320, 180}, false},
		{1998, 1080, 1920, size{1920, 1038}, true},
	} {
		got, scaled := resultSize(tc.width, tc.height, tc.maxWidth)
		if got != tc.want || scaled != tc.scaled {
			t.Errorf("%dx%d with maxWidth %d: got %v %v, want %v %v", tc.width, tc.height, tc.maxWidth, got, scaled, tc.want, tc.scaled)
		}
		spec := h264Spec(t)
		spec.Video.MaxWidth = int32(tc.maxWidth)
		p, err := Build(file(900*mib, video("hevc", tc.width, tc.height)), spec, Options{})
		if err != nil || p.Width != tc.want.width || p.Height != tc.want.height || p.Scaled != tc.scaled {
			t.Errorf("%dx%d with maxWidth %d: plan %v, %v", tc.width, tc.height, tc.maxWidth, p, err)
		}
	}
}
