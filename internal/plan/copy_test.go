package plan

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/Toastyice/ffkube/api/v1alpha1"
	"github.com/Toastyice/ffkube/internal/media"
)

func copyTo(c v1alpha1.Container) *v1alpha1.TranscodeProfileSpec {
	return &v1alpha1.TranscodeProfileSpec{Container: c, Video: v1alpha1.VideoSpec{Copy: &v1alpha1.CopySpec{}}, Attachments: v1alpha1.AttachmentsKeep}
}

func TestCopyRefusesWhatWouldBeLost(t *testing.T) {
	const mkv, mp4, mov = "mkv", "mp4", "mov"
	side := func(kinds ...string) (out []media.SideData) {
		for _, k := range kinds {
			out = append(out, media.SideData{Type: k})
		}
		return out
	}
	dolby := func(profile int) []media.SideData {
		return []media.SideData{{Type: "DOVI configuration record", DolbyVision: media.DolbyVision{Profile: profile}}}
	}
	const plus = "HDR Dynamic Metadata SMPTE2094-40 (HDR10+)"
	for _, tc := range []struct {
		name    string
		video   media.Stream
		allowed []string
	}{
		{"h264", media.Stream{Codec: "h264"}, []string{mkv, mp4, mov}},
		{"hevc", media.Stream{Codec: "hevc"}, []string{mkv, mp4, mov}},
		{"av1", media.Stream{Codec: "av1"}, []string{mkv, mp4}},
		{"prores", media.Stream{Codec: "prores"}, []string{mkv, mov}},
		{"vc1", media.Stream{Codec: "vc1"}, []string{mkv}},
		{"rawvideo", media.Stream{Codec: "rawvideo"}, nil},
		{"a new codec", media.Stream{Codec: "vvc"}, nil},
		{"HDR10", media.Stream{Codec: "hevc", Transfer: "smpte2084"}, []string{mkv, mp4, mov}},
		{"HLG", media.Stream{Codec: "hevc", Transfer: "arib-std-b67"}, []string{mkv, mp4, mov}},
		{"HDR10+ H.265", media.Stream{Codec: "hevc", FrameData: side(plus)}, []string{mkv, mp4, mov}},
		{"HDR10+ VP9", media.Stream{Codec: "vp9", FrameData: side(plus)}, []string{mkv}},
		{"HDR10+ AV1", media.Stream{Codec: "av1", FrameData: side(plus)}, nil},
		{"other dynamic HDR", media.Stream{Codec: "hevc", FrameData: side("HDR Dynamic Metadata SMPTE2094-50")}, nil},
		{"Dolby Vision 5", media.Stream{Codec: "hevc", SideData: dolby(5)}, []string{mkv}},
		{"Dolby Vision 7", media.Stream{Codec: "hevc", SideData: dolby(7)}, []string{mkv}},
		{"Dolby Vision 8", media.Stream{Codec: "hevc", SideData: dolby(8)}, []string{mkv, mp4}},
		{"Dolby Vision 9", media.Stream{Codec: "hevc", SideData: dolby(9)}, nil},
		{"Dolby Vision AV1", media.Stream{Codec: "av1", SideData: dolby(10)}, nil},
		{"Dolby Vision only in the frames", media.Stream{Codec: "hevc", FrameData: side("Dolby Vision RPU Data")}, []string{mkv}},
		{"transparent", media.Stream{Codec: "vp9", Tags: map[string]string{"ALPHA_MODE": "1"}}, []string{mkv}},
		{"3D", media.Stream{Codec: "h264", SideData: side("Stereo 3D")}, []string{mkv}},
		{"360 degrees", media.Stream{Codec: "h264", SideData: side("Spherical Mapping")}, []string{mkv}},
		{"changing settings", media.Stream{Codec: "hevc", SetsChange: true}, []string{mkv}},
	} {
		for _, c := range []string{mkv, mp4, mov} {
			v := tc.video
			v.Type, v.Width, v.Height = "video", 1920, 1080
			p, err := Build(file(900*mib, v), copyTo(v1alpha1.Container(c)), Options{})
			if want := slices.Contains(tc.allowed, c); want != (err == nil) {
				t.Errorf("%s to %s: %v", tc.name, c, err)
			} else if !want && !errors.Is(err, ErrUnsupported) {
				t.Errorf("%s to %s would be retried: %v", tc.name, c, err)
			}
			if err != nil {
				if hint := strings.Contains(err.Error(), "container: mkv"); hint && c == mkv {
					t.Errorf("%s: bad advice: %v", tc.name, err)
				}
				continue
			}
			if !p.Video().Copied() || p.Video().Codec != v.Codec || p.Extension() != "."+c || arg(p, "-c:0") != "copy" || slices.Contains(p.Args("in", "out"), "-vf") {
				t.Errorf("%s to %s: %q", tc.name, c, p.Args("in", "out"))
			}
			if want := tc.name == "Dolby Vision 8" && c == mp4; want != (arg(p, "-strict") == "unofficial") {
				t.Errorf("%s to %s: -strict %q", tc.name, c, arg(p, "-strict"))
			}
		}
	}
}

func TestCopyTags(t *testing.T) {
	for _, tc := range []struct {
		to       v1alpha1.Container
		tag, set string
	}{{"mkv", "dvh1", "hvc1"}, {"mkv", "dvhe", "hvc1"}, {"mkv", "hev1", ""}, {"mp4", "hev1", "hvc1"}, {"mov", "hev1", "hvc1"}} {
		v := video("hevc", 1920, 1080)
		v.CodecTag = tc.tag
		if tc.tag[0] == 'd' {
			v.SideData = []media.SideData{{Type: "DOVI configuration record", DolbyVision: media.DolbyVision{Profile: 5}}}
		}
		p, err := Build(file(900*mib, v), copyTo(tc.to), Options{})
		if err != nil {
			t.Fatal(err)
		}
		if got := arg(p, "-tag:0"); got != tc.set {
			t.Errorf("%s to %s: tag %q, want %q", tc.tag, tc.to, got, tc.set)
		}
	}
}

// A copy needs no even sizes, and the other rules of the profile still apply.
func TestCopyKeepsTheOtherRules(t *testing.T) {
	v := video("h264", 1919, 1079)
	v.FieldOrder = "tt"
	v.SideData = []media.SideData{{Type: "Display Matrix", Rotation: 90}}
	spec := copyTo("mp4")
	spec.Audio.KeepLanguages = []string{"jpn"}
	p, err := Build(file(900*mib, v, track("audio", "aac", "eng"), track("audio", "aac", "jpn"), track("subtitle", "subrip", "eng"),
		track("subtitle", "hdmv_pgs_subtitle", "eng"), track("attachment", "ttf", "")), spec, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if summary(p) != "0:copy 2:copy 3:mov_text" || p.Width != 1919 || p.Height != 1079 || !p.Unchanged || p.Progressive || len(p.Dropped) != 3 {
		t.Errorf("%s %+v", summary(p), p)
	}
	if len(p.Warning) != 1 { // about the picture subtitles, not about interlaced video
		t.Errorf("%q", p.Warning)
	}
}

func TestNothingToDo(t *testing.T) {
	cover := media.Stream{Type: "video", Codec: "mjpeg", Width: 600, Height: 900, Disposition: map[string]int{"attached_pic": 1}}
	font := track("attachment", "ttf", "")
	german := func(s *v1alpha1.TranscodeProfileSpec) { s.Audio.KeepLanguages = []string{"deu"} }
	japanese := func(s *v1alpha1.TranscodeProfileSpec) { s.Audio.DefaultLanguages = []string{"jpn"} }
	marked := func(lang string, def int) media.Stream {
		s := track("audio", "aac", lang)
		s.Disposition = map[string]int{"default": def}
		return s
	}
	hevc := func(tag string) media.Stream {
		v := video("hevc", 1920, 1080)
		v.CodecTag = tag
		return v
	}
	h264 := video("h264", 1920, 1080)
	for _, tc := range []struct {
		name, path, container, to string
		streams                   []media.Stream
		change                    func(*v1alpha1.TranscodeProfileSpec)
		moved                     bool
	}{
		{"mkv", "a.mkv", "mkv", "mkv", []media.Stream{h264, track("audio", "truehd", "eng"), track("subtitle", "ass", "deu"), font}, nil, true},
		{"mkv with a cover", "a.MKV", "mkv", "mkv", []media.Stream{h264, cover}, nil, true},
		{"mkv with a codec that would be refused", "a.mkv", "mkv", "mkv", []media.Stream{video("cinepak", 640, 480)}, nil, true},
		{"only German, and it is", "a.mkv", "mkv", "mkv", []media.Stream{h264, track("audio", "aac", "ger")}, german, true},
		{"mp4", "a.mp4", "mp4", "mp4", []media.Stream{hevc("hvc1"), track("audio", "aac", "eng"), track("subtitle", "mov_text", "eng"), track("data", "bin_data", "")}, nil, true},
		{"mp4 with Dolby Vision", "a.mp4", "mp4", "mp4", []media.Stream{hevc("dvh1")}, nil, true},
		{"the right default", "a.mkv", "mkv", "mkv", []media.Stream{h264, marked("eng", 0), marked("jpn", 1)}, japanese, true},
		{"the wrong default", "a.mkv", "mkv", "mkv", []media.Stream{h264, marked("eng", 1), marked("jpn", 0)}, japanese, false},
		{"two defaults", "a.mkv", "mkv", "mkv", []media.Stream{h264, marked("eng", 1), marked("jpn", 1)}, japanese, false},
		{"no track for the default", "a.mkv", "mkv", "mkv", []media.Stream{h264, marked("eng", 0), marked("ger", 0)}, japanese, true},
		{"mov", "a.mov", "mov", "mov", []media.Stream{video("prores", 1920, 1080), track("audio", "pcm_s24le", "")}, nil, true},

		{"mp4 to mkv", "a.mp4", "mp4", "mkv", []media.Stream{h264}, nil, false},
		{"mov to mp4", "a.mov", "mov", "mp4", []media.Stream{h264}, nil, false},
		{"webm with the wrong name", "a.mkv", "", "mkv", []media.Stream{h264}, nil, false},
		{"mkv with the wrong name", "a.mp4", "mkv", "mkv", []media.Stream{h264}, nil, false},
		{"mp4 that Apple cannot play", "a.mp4", "mp4", "mp4", []media.Stream{hevc("hev1")}, nil, false},
		{"another language", "a.mkv", "mkv", "mkv", []media.Stream{h264, track("audio", "aac", "eng"), track("audio", "aac", "deu")}, german, false},
		{"fonts to remove", "a.mkv", "mkv", "mkv", []media.Stream{h264, font}, func(s *v1alpha1.TranscodeProfileSpec) { s.Attachments = v1alpha1.AttachmentsRemove }, false},
		{"audio to convert", "a.mkv", "mkv", "mkv", []media.Stream{h264, track("audio", "flac", "eng")}, func(s *v1alpha1.TranscodeProfileSpec) {
			s.Audio.ConvertLossless = &v1alpha1.AudioEncodeSpec{Codec: "aac", Bitrate: "128k"}
		}, false},
		{"subtitles to convert", "a.mkv", "mkv", "mkv", []media.Stream{h264, track("subtitle", "mov_text", "eng")}, nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			info := file(900*mib, tc.streams...)
			info.Path, info.Container = tc.path, tc.container
			spec := copyTo(v1alpha1.Container(tc.to))
			if tc.change != nil {
				tc.change(spec)
			}
			p, err := Build(info, spec, Options{})
			if err != nil || p.Move != tc.moved {
				t.Fatalf("%+v, %v", p, err)
			}
			if v := tc.streams[0]; NeedsParameterSets(info, v, spec) != (!tc.moved && v.Codec == "hevc" && tc.to != "mkv") {
				t.Error("reads the file for nothing, or not although it must")
			}
			// Other profiles encode, whatever the file is.
			spec.Video = v1alpha1.VideoSpec{PixelFormat: "yuv420p", X265: &v1alpha1.X265Spec{Preset: "slow", CRF: []v1alpha1.CRFRule{{Value: 20}}}}
			if p, err := Build(info, spec, Options{}); err == nil && p.Move {
				t.Error("moved by an x265 profile")
			}
		})
	}
}
