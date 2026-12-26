package plan

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/Toastyice/ffkube/api/v1alpha1"
	"github.com/Toastyice/ffkube/internal/media"
)

// What an encoder asks for must reach the command line, and a fallback to the
// original video must not keep any of it.
func TestUnchangedVideo(t *testing.T) {
	v := video("hevc", 1921, 1081)
	v.SideData = []media.SideData{{Type: "Display Matrix", Rotation: 90}}
	v.Tags = map[string]string{"BPS": "1"}
	enc := encoding{encoder: "ffv1", codec: "ffv1", args: []string{"-level", "3"}, reason: "lossless", pixelFormat: "yuv444p",
		unchanged: true, inputArgs: []string{"-noautorotate"}, outputArgs: []string{"-shortest"}}
	p := &Plan{Progressive: true, frames: 1, container: containers[v1alpha1.ContainerMKV]}
	p.addVideo(v, enc, &v1alpha1.VideoSpec{}, scan{})
	if !p.Unchanged || p.Progressive || p.Width != 1921 || p.Height != 1081 || p.PixelFormat != "yuv444p" {
		t.Errorf("%+v", p)
	}
	args := p.Args("in", "out")
	if slices.Contains(args, "-vf") {
		t.Errorf("the picture would be changed: %q", args)
	}
	at := func(s string) int { return slices.Index(args, s) }
	if in := at("-noautorotate"); in < 0 || in > at("-i") {
		t.Errorf("input options at the wrong place: %q", args)
	}
	if out := at("-shortest"); out < at("-c:0") || out > at("-f") {
		t.Errorf("output options at the wrong place: %q", args)
	}
	if arg(p, "-metadata:s:0") != "BPS=" {
		t.Errorf("old statistics stay: %q", args)
	}
	kept := p.KeepVideo("x")
	if args := kept.Args("in", "out"); slices.Contains(args, "-noautorotate") || slices.Contains(args, "-shortest") || kept.PixelFormat != "" {
		t.Errorf("%q", args)
	}

	enc.encoder, enc.codec = "copy", "hevc"
	p = &Plan{frames: 1, container: containers[v1alpha1.ContainerMKV]}
	p.addVideo(v, enc, &v1alpha1.VideoSpec{}, scan{})
	if !p.Video().Copied() || arg(p, "-metadata:s:0") != "" {
		t.Errorf("the statistics of a copy are still true: %q", p.Args("in", "out"))
	}
}

// Copy leaves these empty, also for videos that are marked as interlaced.
func TestEmptyInterlacedLooksAtNothing(t *testing.T) {
	spec := load(t, "anime-h265")
	spec.Video.Interlaced = ""
	v := video("h264", 1920, 1080)
	v.FieldOrder = "tt"
	p, err := Build(file(900*mib, v), spec, Options{})
	if err != nil || p.Progressive || p.Deinterlaced {
		t.Errorf("%+v, %v", p, err)
	}
	for policy, want := range map[v1alpha1.InterlacedPolicy]bool{"": false, "Ignore": false, "Refuse": true, "Deinterlace": true} {
		if got := ChecksPictures(&v1alpha1.VideoSpec{Interlaced: policy}); got != want {
			t.Errorf("%q: got %v", policy, got)
		}
	}
	// An empty hdr is not a permission.
	spec.Video.HDR = ""
	v.Transfer = "smpte2084"
	if _, err := Build(file(900*mib, v), spec, Options{}); !errors.Is(err, ErrUnsupported) {
		t.Errorf("HDR10 with an empty hdr: %v", err)
	}
}

func TestMOV(t *testing.T) {
	v := video("hevc", 1920, 1080)
	for _, tc := range []struct {
		name    string
		streams []media.Stream
		want    string // empty if it is refused
		warn    string // or the error
	}{
		{"audio it stores", []media.Stream{v, track("audio", "pcm_s24be", "eng"), track("audio", "eac3", "eng"), track("audio", "alac", "eng")}, "0:libx265 1:copy 2:copy 3:copy", ""},
		{"flac", []media.Stream{v, track("audio", "flac", "eng")}, "", "convertLossless"},
		{"opus", []media.Stream{v, track("audio", "opus", "eng")}, "", "convertLossy"},
		{"wma", []media.Stream{v, track("audio", "wmav2", "eng")}, "", "convertLossy"},
		{"dts", []media.Stream{v, track("audio", "dts", "eng")}, "", "convertLossy"},
		{"subtitles and fonts", []media.Stream{v, track("audio", "aac", "eng"), track("subtitle", "subrip", "eng"), track("attachment", "ttf", "")}, "0:libx265 1:copy 2:mov_text", ""},
		{"picture subtitles", []media.Stream{v, track("audio", "aac", "eng"), track("subtitle", "hdmv_pgs_subtitle", "eng")}, "0:libx265 1:copy", "MOV cannot store it"},
		{"a language it has no code for", []media.Stream{v, track("audio", "aac", "nob")}, "0:libx265 1:copy", `MOV cannot store "nob"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			spec := load(t, "gameplay-h265")
			spec.Container = v1alpha1.ContainerMOV
			spec.Audio.ConvertLossless = nil
			p, err := Build(file(900*mib, tc.streams...), spec, Options{})
			if tc.want == "" {
				if !errors.Is(err, ErrUnsupported) || !strings.Contains(err.Error(), tc.warn) {
					t.Errorf("got %v, want %q", err, tc.warn)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got := summary(p); got != tc.want {
				t.Errorf("got %q, want %q", got, tc.want)
			}
			if warnings := strings.Join(p.Warning, " "); (tc.warn == "") != (warnings == "") || !strings.Contains(warnings, tc.warn) {
				t.Errorf("warnings %q, want %q", warnings, tc.warn)
			}
			if p.Extension() != ".mov" || arg(p, "-f") != "mov" || arg(p, "-tag:0") != "hvc1" {
				t.Errorf("%q", p.Args("in", "out"))
			}
		})
	}
}

// The verification compares languages after reading them back.
func TestMOVLanguagesCanBeReadBack(t *testing.T) {
	codes := strings.Fields(movSameLanguages)
	for l := range movLanguages {
		codes = append(codes, l)
	}
	for _, l := range codes {
		if n := media.NormalizeLanguage(l); n != l {
			t.Errorf("%s can never be looked up, because it is read as %s", l, n)
		}
		code, ok := movLanguage(l)
		if got := media.NormalizeLanguage(code); !ok || got != l {
			t.Errorf("%s is written as %q and read back as %s", l, code, got)
		}
	}
}

func sampled(codec, format, raw string) media.Stream {
	s := track("audio", codec, "jpn")
	s.SampleFormat, s.RawBits, s.Channels, s.ChannelLayout = format, raw, 2, "stereo"
	return s
}

func TestPCM(t *testing.T) {
	for _, tc := range []struct {
		name string
		to   v1alpha1.Container
		s    media.Stream
		want string // empty if it is refused
	}{
		{"8 bits", "mkv", sampled("flac", "u8", "8"), "pcm_s16le"},
		{"16 bits", "mkv", sampled("flac", "s16", "16"), "pcm_s16le"},
		{"20 bits", "mkv", sampled("truehd", "s32", "20"), "pcm_s24le"},
		{"24 bits", "mov", sampled("flac", "s32", "24"), "pcm_s24le"},
		{"truehd", "mkv", sampled("truehd", "s32", ""), "pcm_s24le"},
		{"32 bits", "mkv", sampled("flac", "s32", "32"), "pcm_s32le"},
		{"float", "mkv", sampled("wavpack", "fltp", "32"), "pcm_f32le"},
		{"double", "mkv", sampled("pcm_f64be", "dbl", ""), "pcm_f64le"},
		{"64 bits", "mov", sampled("pcm_s64le", "s64", ""), ""},
		{"nobody knows", "mkv", sampled("flac", "", ""), "pcm_s24le"},
		{"lossy", "mkv", sampled("aac", "fltp", ""), "pcm_s24le"},
		{"lossy with 16 bits", "mkv", sampled("mp2", "s16p", ""), "pcm_s24le"},
		{"already", "mkv", sampled("pcm_s16be", "s16", ""), "copy"},
		{"already in mov", "mov", sampled("pcm_f32be", "flt", ""), "copy"},
		{"a form that mkv cannot store", "mkv", sampled("pcm_f32be", "flt", ""), "pcm_f32le"},
		{"a form that mov cannot store", "mov", sampled("pcm_alaw", "s16", ""), "pcm_s16le"},
		{"from a Blu-ray", "mkv", sampled("pcm_bluray", "s32", "24"), "pcm_s24le"},
		{"from a DVD", "mkv", sampled("pcm_dvd", "s16", ""), "pcm_s16le"},
	} {
		spec := load(t, "gameplay-h265")
		pcm := v1alpha1.AudioEncodeSpec{Codec: "pcm"}
		spec.Container = tc.to
		spec.Audio = v1alpha1.AudioSpec{ConvertLossless: &pcm,
			ConvertLossy: &v1alpha1.AudioLossySpec{From: []v1alpha1.LossyAudioCodec{"aac", "mp2"}, AudioEncodeSpec: pcm}}
		p, err := Build(file(900*mib, video("h264", 1920, 1080), tc.s), spec, Options{})
		if tc.want == "" {
			if !errors.Is(err, ErrUnsupported) {
				t.Errorf("%s: %v", tc.name, err)
			}
			continue
		}
		if err != nil {
			t.Errorf("%s: %v", tc.name, err)
			continue
		}
		o := p.Outputs[1]
		if o.Encoder != tc.want || !o.Copied() && (o.Codec != tc.want || len(o.Args) != 0 || o.Channels != 2) {
			t.Errorf("%s: got %+v, want %s", tc.name, o, tc.want)
		}
	}
}

// ffmpeg's FLAC encoder silently writes at most 24 bits.
func TestFLACNeverCutsBits(t *testing.T) {
	for _, tc := range []struct {
		name string
		to   v1alpha1.Container
		s    media.Stream
		want string // empty if it is refused
	}{
		{"24 bits", "mkv", sampled("pcm_s24le", "s32", "24"), "flac"},
		{"truehd", "mkv", sampled("truehd", "s32", ""), "flac"},
		{"32 bits", "mkv", sampled("pcm_s32le", "s32", "32"), "copy"},
		{"float", "mkv", sampled("pcm_f32le", "flt", ""), "copy"},
		{"wavpack float", "mkv", sampled("wavpack", "fltp", "32"), "copy"},
		{"32 bits to mp4", "mp4", sampled("pcm_s32le", "s32", "32"), ""},
		{"float to mp4", "mp4", sampled("pcm_f32le", "flt", ""), ""},
		{"float that mkv cannot store", "mkv", sampled("pcm_f32be", "flt", ""), ""},
	} {
		spec := load(t, "gameplay-h265")
		spec.Container = tc.to
		spec.Audio = v1alpha1.AudioSpec{ConvertLossless: &v1alpha1.AudioEncodeSpec{Codec: "flac"}}
		p, err := Build(file(900*mib, video("h264", 1920, 1080), tc.s), spec, Options{})
		if tc.want == "" {
			if !errors.Is(err, ErrUnsupported) {
				t.Errorf("%s: %v", tc.name, err)
			}
			continue
		}
		if err != nil {
			t.Errorf("%s: %v", tc.name, err)
			continue
		}
		if got := p.Outputs[1].Encoder; got != tc.want || (got == "copy") != (len(p.Warning) == 1) {
			t.Errorf("%s: got %s, want %s, warnings %q", tc.name, got, tc.want, p.Warning)
		}
	}
}

// ffmpeg would fail for these, and Kubernetes would try again and again.
func TestMKVRefusesAudioItCannotStore(t *testing.T) {
	spec := load(t, "gameplay-h265")
	spec.Audio = v1alpha1.AudioSpec{}
	_, err := Build(file(900*mib, video("h264", 1920, 1080), sampled("pcm_bluray", "s32", "24")), spec, Options{})
	if !errors.Is(err, ErrUnsupported) || strings.Contains(err.Error(), "container: mkv") {
		t.Errorf("got %v", err)
	}
}
