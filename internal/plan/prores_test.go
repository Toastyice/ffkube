package plan

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Toastyice/ffkube/api/v1alpha1"
	"github.com/Toastyice/ffkube/internal/media"
)

func toProRes(t *testing.T) *v1alpha1.TranscodeProfileSpec {
	s := load(t, "example-prores")
	s.Skip = nil
	return s
}

func pixels(format string) media.Stream {
	v := video("h264", 1920, 1080)
	v.PixelFormat = format
	return v
}

func TestProRes(t *testing.T) {
	for profile, number := range map[v1alpha1.ProResProfile]string{"Proxy": "0", "LT": "1", "Standard": "2", "HQ": "3"} {
		spec := toProRes(t)
		spec.Video.ProRes.Profile = profile
		p, err := Build(file(900*mib, pixels("yuv420p"), sampled("aac", "fltp", "")), spec, Options{Threads: 3})
		if err != nil {
			t.Fatal(err)
		}
		want := []string{"-c:0", "prores_ks", "-profile:0", number, "-vendor", "apl0", "-pix_fmt", "yuv422p10le", "-threads:0", "3"}
		args := p.Args("in", "out")
		if i := slices.Index(args, "-c:0"); i < 0 || !slices.Equal(args[i:i+len(want)], want) {
			t.Errorf("%s: %q", profile, args)
		}
		if p.PixelFormat != "yuv422p10le" || p.Video().Codec != "prores" || p.Extension() != ".mov" || summary(p) != "0:prores_ks 1:pcm_s24le" {
			t.Errorf("%s: %+v", profile, p)
		}
	}
}

func TestProResRefuses(t *testing.T) {
	matrix := func(m string) media.Stream { v := pixels("yuv420p"); v.Matrix = m; return v }
	labelled := pixels("yuv420p")
	labelled.FieldOrder = "tt"
	hdr := pixels("yuv420p10le")
	hdr.Transfer = "smpte2084"
	for _, tc := range []struct {
		name   string
		v      media.Stream
		change func(*v1alpha1.VideoSpec)
		want   string // part of the error; empty if it is converted
	}{
		{"usual", pixels("yuv420p"), nil, ""},
		{"full colour range", pixels("yuvj420p"), nil, ""},
		{"10 bits", pixels("yuv420p10le"), nil, ""},
		{"12 bits", pixels("yuv444p12le"), nil, ""},
		{"DV", pixels("yuv411p"), nil, ""},
		{"capture card", pixels("uyvy422"), nil, ""},
		{"rgb", pixels("gbrp"), nil, "RGB"},
		{"10-bit rgb", pixels("gbrp10le"), nil, "RGB"},
		{"screen recording", pixels("bgr0"), nil, "RGB"},
		{"rgb by its matrix", func() media.Stream { v := pixels("yuv444p"); v.Matrix = "gbr"; return v }(), nil, "RGB"},
		{"alpha", pixels("yuva420p"), nil, "transparent"},
		{"alpha in ProRes 4444", pixels("yuva444p12le"), nil, "transparent"},
		{"alpha with rgb", pixels("rgba"), nil, "transparent"},
		{"planar alpha with rgb", pixels("gbrap"), nil, "transparent"},
		{"alpha without colour", pixels("ya8"), nil, "transparent"},
		{"palette", pixels("pal8"), nil, "transparent"},
		{"only brightness", pixels("gray"), nil, "not supported"},
		{"ProRes RAW", pixels("bayer_rggb16le"), nil, "not supported"},
		{"unknown", pixels(""), nil, "unknown"},
		{"known matrix", matrix("bt470bg"), nil, ""},
		{"no matrix", matrix("unknown"), nil, ""},
		{"other matrix", matrix("ycgco"), nil, "matrix"},
		{"marked as interlaced", labelled, nil, "Deinterlace"},
		{"the same with an empty setting", labelled, func(s *v1alpha1.VideoSpec) { s.Interlaced = "" }, "Deinterlace"},
		// No picture was counted here, so the label decides.
		{"deinterlaced", labelled, func(s *v1alpha1.VideoSpec) { s.Interlaced = v1alpha1.InterlacedDeinterlace }, ""},
		{"HDR10", hdr, nil, "hdr: Keep"},
		{"HDR10 is kept", hdr, func(s *v1alpha1.VideoSpec) { s.HDR = v1alpha1.HDRKeep }, ""},
	} {
		spec := toProRes(t)
		spec.Video.Interlaced = v1alpha1.InterlacedIgnore
		spec.Video.HDR = v1alpha1.HDRRefuse
		if tc.change != nil {
			tc.change(&spec.Video)
		}
		_, err := Build(file(900*mib, tc.v), spec, Options{})
		if tc.want == "" && err != nil || tc.want != "" && (!errors.Is(err, ErrUnsupported) || !strings.Contains(err.Error(), tc.want)) {
			t.Errorf("%s: got %v, want %q", tc.name, err, tc.want)
		}
	}
}

func TestProResSize(t *testing.T) {
	const mb = 1e6
	spec := toProRes(t)
	sound := sampled("flac", "s32", "24")
	sound.SampleRate, sound.Channels, sound.ChannelLayout = "48000", 6, "5.1"
	copied := track("audio", "aac", "eng")
	// An hour with 25 pictures per second.
	hour := media.Track{Packets: 90000, End: time.Hour}
	size := func(profile v1alpha1.ProResProfile, v media.Stream, audio ...media.Stream) (int64, int64) {
		spec.Video.ProRes.Profile = profile
		spec.Audio = v1alpha1.AudioSpec{ConvertLossless: &v1alpha1.AudioEncodeSpec{Codec: "pcm"}}
		p, err := Build(file(900*mib, append([]media.Stream{v}, audio...)...), spec, Options{})
		if err != nil {
			t.Fatal(err)
		}
		return p.ProResSize(profile, media.Tracks{0: hour, 1: {Bytes: 500 * mb, End: time.Hour}})
	}
	sized := func(w, h int) media.Stream { v := pixels("yuv420p"); v.Width, v.Height = w, h; return v }
	// The rates in Mbit/s were measured with pictures full of noise.
	for _, tc := range []struct {
		profile v1alpha1.ProResProfile
		v       media.Stream
		mbit    float64
	}{
		{"Proxy", sized(1920, 1080), 40}, {"LT", sized(1920, 1080), 90}, {"Standard", sized(1920, 1080), 129},
		{"HQ", sized(1920, 1080), 194}, {"HQ", sized(3840, 2160), 772}, {"HQ", sized(720, 576), 63},
	} {
		least, most := size(tc.profile, tc.v)
		want := tc.mbit * mb / 8 * 3600
		if m := float64(most); m < want || m > 1.08*want || least <= 0 || least > most/5 {
			t.Errorf("%s %dx%d: %d to %d, want up to %.0f", tc.profile, tc.v.Width, tc.v.Height, least, most, want)
		}
	}
	least, most := size("HQ", sized(1920, 1080))
	// 48000 numbers of 3 bytes for 6 channels.
	const pcm = 48000 * 3 * 6 * 3600
	if l, m := size("HQ", sized(1920, 1080), sound); l-least < pcm*97/100 || l-least > pcm || m-most < pcm || m-most > pcm*103/100 {
		t.Errorf("pcm adds %d to %d, want about %d", l-least, m-most, pcm)
	}
	if l, m := size("HQ", sized(1920, 1080), copied); l-least < 490*mb-1 || l-least > 500*mb || m-most < 500*mb {
		t.Errorf("a copy adds %d to %d", l-least, m-most)
	}
}
