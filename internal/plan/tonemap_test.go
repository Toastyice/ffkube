package plan

import (
	"errors"
	"strings"
	"testing"

	"github.com/Toastyice/ffkube/api/v1alpha1"
	"github.com/Toastyice/ffkube/internal/media"
)

func TestToneMap(t *testing.T) {
	light := func(n int) media.SideData {
		return media.SideData{Type: "Content light level metadata", MaxContent: n}
	}
	display := media.SideData{Type: "Mastering display metadata", RedX: "1/2", RedY: "1/2", GreenX: "1/2", GreenY: "1/2", BlueX: "1/2", BlueY: "1/2",
		WhiteX: "1/2", WhiteY: "1/2", MinLuminance: "1/10000", MaxLuminance: "40000000/10000"}
	type stream = media.Stream
	for _, tc := range []struct {
		name   string
		change func(*stream)
		want   string // a part of the filter, or of the error
		fails  bool
	}{
		{"no brightness data", func(*stream) {}, "peak=4.926", false},
		{"brightest pixel", func(s *stream) { s.FrameData = []media.SideData{display, light(600)} }, "peak=2.956", false},
		{"only the screen", func(s *stream) { s.FrameData = []media.SideData{display, light(0)} }, "peak=19.704", false},
		{"dark film", func(s *stream) { s.FrameData = []media.SideData{light(90)} }, "peak=1.000", false},
		{"nonsense", func(s *stream) { s.FrameData = []media.SideData{light(65535)} }, "peak=4.926", false},
		{"HLG has a fixed peak", func(s *stream) { s.Transfer = "arib-std-b67"; s.FrameData = []media.SideData{light(600)} }, "peak=4.926", false},
		{"names nothing else", func(*stream) {}, "color_primaries=bt2020:color_trc=smpte2084:colorspace=bt2020nc:range=tv", false},
		{"P3 with the full range", func(s *stream) { s.Primaries, s.Range = "smpte432", "pc" }, "color_primaries=smpte432:color_trc=smpte2084:colorspace=bt2020nc:range=pc", false},
		{"Dolby Vision", func(s *stream) { s.CodecTag = "dvh1" }, "Dolby Vision", true},
		{"unknown curve", func(s *stream) {
			s.Transfer = "bt709"
			s.FrameData = []media.SideData{{Type: "HDR Dynamic Metadata SMPTE2094-40 (HDR10+)"}}
		}, "brightness curve", true},
		{"other matrix", func(s *stream) { s.Matrix = "ictcp" }, "matrix", true},
		{"RGB", func(s *stream) { s.PixelFormat = "gbrp10le" }, "matrix", true},
		{"other primaries", func(s *stream) { s.Primaries = "bt470m" }, "primaries", true},
	} {
		v := video("hevc", 1920, 1080)
		v.Transfer = "smpte2084"
		tc.change(&v)
		spec := load(t, "anime-h265")
		spec.Video.HDR = v1alpha1.HDRToneMap
		p, err := Build(file(900*mib, v), spec, Options{})
		if tc.fails {
			if !errors.Is(err, ErrUnsupported) || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("%s: got %v", tc.name, err)
			}
			continue
		}
		if err != nil || !p.ToneMapped || !strings.Contains(arg(p, "-vf"), tc.want) {
			t.Errorf("%s: got %v, %v", tc.name, p, err)
		}
	}

	// It is slow, so it comes after the picture is smaller.
	v := video("hevc", 3840, 2160)
	v.Transfer, v.Picture = "smpte2084", media.Area{X: 0, Y: 280, Width: 3840, Height: 1600}
	spec := cropping(t)
	spec.Video.HDR, spec.Video.MaxWidth = v1alpha1.HDRToneMap, 1920
	p, err := Build(file(900*mib, v), spec, Options{})
	if err != nil || !strings.HasPrefix(arg(p, "-vf"), "crop=3840:1600:0:280,scale=1920:-2,setparams=") {
		t.Errorf("%v, %v", p, err)
	}
	normal, err := Build(file(900*mib, video("h264", 1920, 1080)), spec, Options{})
	if err != nil || normal.ToneMapped || strings.Contains(arg(normal, "-vf"), "tonemap") {
		t.Errorf("a normal video is changed: %v, %v", normal, err)
	}
}
