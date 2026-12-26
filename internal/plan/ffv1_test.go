package plan

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/Toastyice/ffkube/api/v1alpha1"
	"github.com/Toastyice/ffkube/internal/media"
)

func ffv1Spec() *v1alpha1.TranscodeProfileSpec {
	return &v1alpha1.TranscodeProfileSpec{Container: "mkv", Video: v1alpha1.VideoSpec{FFV1: &v1alpha1.FFV1Spec{}, HDR: "Refuse", Interlaced: "Ignore"}}
}

func TestFFV1(t *testing.T) {
	v := video("prores", 1921, 1081)
	v.PixelFormat, v.Range, v.FieldOrder = "yuv422p10le", "tv", "tt"
	v.SideData = []media.SideData{{Type: "Display Matrix", Rotation: 90}}
	p, err := Build(file(900*mib, v, track("audio", "pcm_s24le", "eng")), ffv1Spec(), Options{Threads: 3})
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Warning) != 0 || !p.Lossless || !p.Unchanged || p.Width != 1921 || p.Height != 1081 || p.PixelFormat != "yuv422p10le" {
		t.Errorf("%+v", p)
	}
	args := strings.Join(p.Args("in", "out"), " ")
	for _, want := range []string{
		"-v level+warning -noautorotate -reinit_filter:v 0 -i file:in",
		"-c:0 ffv1 -level:0 3 -coder:0 range_tab -context:0 0 -g:0 1 -slicecrc:0 1 -pix_fmt:0 yuv422p10le -fps_mode:0 passthrough -threads:0 3 -color_range:0 tv",
		"-c:1 copy", "-f matroska file:out",
	} {
		if !strings.Contains(args, want) {
			t.Errorf("%q is missing in %q", want, args)
		}
	}
	if strings.Contains(args, "-vf") {
		t.Errorf("the picture would be changed: %q", args)
	}

	// The fallback of minSavingPercent is a copy, but it must be proven too.
	if kept := p.KeepVideo("x"); !kept.Lossless || !kept.Video().Copied() || strings.Contains(strings.Join(kept.Args("in", "out"), " "), "ffv1") {
		t.Errorf("%+v", kept)
	}
}

func TestFFV1PixelFormats(t *testing.T) {
	for _, tc := range []struct{ format, colours, want string }{
		{"yuvj420p", "pc", "-pix_fmt:0 yuv420p -fps_mode:0 passthrough -threads:0 1 -color_range:0 pc"},
		{"yuv420p10le", "pc", "-color_range:0 pc"},
		{"gbrp10le", "", "-pix_fmt:0 gbrp10le"},
		{"gbrp", "pc", ""},
		{"rgb24", "pc", ""},
		{"nv12", "tv", ""},
		{"bgr0", "pc", ""}, // one byte of each pixel is lost
		{"gbrpf32le", "pc", ""},
		{"yuv422p10be", "tv", ""},
		{"xyz12le", "", ""},
		{"", "", ""},
	} {
		v := video("h264", 1920, 1080)
		v.PixelFormat, v.Range = tc.format, tc.colours
		p, err := Build(file(900*mib, v), ffv1Spec(), Options{})
		if tc.want == "" {
			if !errors.Is(err, ErrUnsupported) || !strings.Contains(err.Error(), `"`+tc.format+`"`) {
				t.Errorf("%s: got %v", tc.format, err)
			}
			continue
		}
		if err != nil {
			t.Errorf("%s: %v", tc.format, err)
			continue
		}
		args := p.Args("in", "out")
		if !strings.Contains(strings.Join(args, " "), tc.want) || slices.Contains(args, "-color_range:0") != (tc.colours != "") {
			t.Errorf("%s: %q, want %q", tc.format, args, tc.want)
		}
	}
}

func TestFFV1WithHDR(t *testing.T) {
	v := video("hevc", 1920, 1080)
	v.PixelFormat, v.Transfer = "yuv420p10le", "smpte2084"
	spec := ffv1Spec()
	if _, err := Build(file(900*mib, v), spec, Options{}); !errors.Is(err, ErrUnsupported) {
		t.Errorf("hdr: Refuse: %v", err)
	}
	spec.Video.HDR = v1alpha1.HDRKeep
	if _, err := Build(file(900*mib, v), spec, Options{}); err != nil {
		t.Errorf("hdr: Keep: %v", err)
	}
	v.SideData = []media.SideData{{Type: "DOVI configuration record"}}
	if _, err := Build(file(900*mib, v), spec, Options{}); !errors.Is(err, ErrUnsupported) {
		t.Errorf("Dolby Vision: %v", err)
	}
}
