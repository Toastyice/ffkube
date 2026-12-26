package plan

import (
	"strings"
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/Toastyice/ffkube/api/v1alpha1"
	"github.com/Toastyice/ffkube/internal/media"
)

func TestSkipRules(t *testing.T) {
	audio := func(codec, prof string) media.Stream {
		return media.Stream{Type: "audio", Codec: codec, Profile: prof, Channels: 6}
	}
	// 100 seconds with 50 MB are 4000 kbit/s.
	normal := func(change func(*media.Info), tracks ...media.Stream) *media.Info {
		v := video("hevc", 1920, 1080)
		v.PixelFormat = "yuv420p10le"
		info := file(50_000_000, append([]media.Stream{v}, tracks...)...)
		info.Duration, info.Container = 100*time.Second, "mkv"
		if change != nil {
			change(info)
		}
		return info
	}
	hdr := func(name string) *media.Info {
		return normal(func(i *media.Info) {
			switch name {
			case "HLG":
				i.Streams[0].Transfer = "arib-std-b67"
			case "HDR10":
				i.Streams[0].Transfer = "smpte2084"
			default:
				i.Streams[0].FrameData = []media.SideData{{Type: name}}
			}
		})
	}
	const hdr10plus, dolby = "HDR Dynamic Metadata SMPTE2094-40 (HDR10+)", "DOVI configuration record"
	size := resource.MustParse("50M")
	type rule = v1alpha1.SkipRule
	for _, tc := range []struct {
		name string
		info *media.Info
		rule rule
		want string // empty: does not match
	}{
		{"codec", normal(nil), rule{Codecs: []string{"av1", "hevc"}}, "hevc"},
		{"other codec", normal(nil), rule{Codecs: []string{"av1"}}, ""},
		{"size at the limit", normal(nil), rule{MaxSize: &size}, ""},
		{"bitrate at the limit", normal(nil), rule{MaxBitrate: "4M"}, "4000 kbit/s"},
		{"bitrate too high", normal(nil), rule{MaxBitrate: "3999k"}, ""},
		{"bitrate without a duration", normal(func(i *media.Info) { i.Duration = 0 }), rule{MaxBitrate: "9999M"}, ""},
		{"all of it", normal(nil), rule{Codecs: []string{"hevc"}, MaxBitrate: "4M", MaxWidth: 1920}, "hevc, 4000 kbit/s, 1920 pixels wide"},
		{"only half of it", normal(nil), rule{Codecs: []string{"hevc"}, MaxBitrate: "3M"}, ""},
		{"at most as wide", normal(nil), rule{MaxWidth: 1919}, ""},
		{"at least as wide", normal(nil), rule{MinWidth: 1920}, "1920 pixels wide"},
		{"too narrow", normal(nil), rule{MinWidth: 1921}, ""},
		{"portrait from a phone", normal(func(i *media.Info) {
			i.Streams[0].SideData = []media.SideData{{Type: "Display Matrix", Rotation: -90}}
		}), rule{MaxWidth: 1080}, "1080 pixels wide"},
		{"duration", normal(nil), rule{MaxDuration: &metav1.Duration{Duration: 100 * time.Second}}, "1m40s long"},
		{"too long", normal(nil), rule{MaxDuration: &metav1.Duration{Duration: 99 * time.Second}}, ""},
		{"unknown duration", normal(func(i *media.Info) { i.Duration = 0 }), rule{MaxDuration: &metav1.Duration{Duration: time.Hour}}, ""},
		{"pixel format", normal(nil), rule{PixelFormats: []string{"yuv420p10le"}}, "yuv420p10le"},
		{"other pixel format", normal(nil), rule{PixelFormats: []string{"yuv420p"}}, ""},
		{"container", normal(nil), rule{Containers: []v1alpha1.Container{"mp4", "mkv"}}, "in mkv"},
		{"unknown container", normal(func(i *media.Info) { i.Container = "" }), rule{Containers: []v1alpha1.Container{"mp4", "mkv", "mov"}}, ""},

		{"dolby vision", hdr(dolby), rule{HDR: []v1alpha1.HDRFormat{"DolbyVision"}}, "Dolby Vision"},
		{"hdr10+", hdr(hdr10plus), rule{HDR: []v1alpha1.HDRFormat{"HLG", "HDR10Plus"}}, "HDR10+"},
		{"hdr10+ is not hdr10", hdr(hdr10plus), rule{HDR: []v1alpha1.HDRFormat{"HDR10"}}, ""},
		{"hdr10", hdr("HDR10"), rule{HDR: []v1alpha1.HDRFormat{"HDR10"}}, "HDR10"},
		{"hlg", hdr("HLG"), rule{HDR: []v1alpha1.HDRFormat{"HLG"}}, "HLG"},
		{"no hdr", normal(nil), rule{HDR: []v1alpha1.HDRFormat{"HDR10", "HDR10Plus", "HLG", "DolbyVision"}}, ""},

		{"every track", normal(nil, audio("aac", "LC"), audio("dts", "DTS")), rule{AudioCodecs: []string{"aac", "dts"}}, "all audio in a listed codec"},
		{"one other track", normal(nil, audio("aac", "LC"), audio("truehd", "")), rule{AudioCodecs: []string{"aac"}}, ""},
		{"dts is not dts-hd", normal(nil, audio("dts", "DTS-HD MA")), rule{AudioCodecs: []string{"dts"}}, ""},
		{"dts-hd", normal(nil, audio("dts", "DTS-HD MA + DTS:X")), rule{AudioCodecs: []string{"dts-hd"}}, "all audio in a listed codec"},
		{"any pcm", normal(nil, audio("pcm_s24le", "")), rule{AudioCodecs: []string{"pcm"}}, "all audio in a listed codec"},
		{"no audio", normal(nil), rule{AudioCodecs: []string{"aac"}}, "all audio in a listed codec"},

		{"atmos in the second track", normal(nil, audio("aac", "LC"), audio("eac3", "Dolby Digital Plus + Dolby Atmos")),
			rule{Audio: []v1alpha1.SpatialAudio{"Atmos"}}, "Dolby Digital Plus + Dolby Atmos"},
		{"atmos is not dts:x", normal(nil, audio("truehd", "Dolby TrueHD + Dolby Atmos")), rule{Audio: []v1alpha1.SpatialAudio{"DTSX"}}, ""},
		{"dts:x", normal(nil, audio("dts", "DTS-HD MA + DTS:X IMAX")), rule{Audio: []v1alpha1.SpatialAudio{"Atmos", "DTSX"}}, "DTS-HD MA + DTS:X IMAX"},
		{"neither", normal(nil, audio("truehd", "")), rule{Audio: []v1alpha1.SpatialAudio{"Atmos", "DTSX"}}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			spec := load(t, "gameplay-h265")
			// The first rule never matches, so the number in the reason is 2.
			spec.Skip = []rule{{Codecs: []string{"none"}}, tc.rule}
			got := skipReason(tc.info, tc.info.Streams[0], spec)
			want := ""
			if tc.want != "" {
				want = "skip rule 2 matches: " + tc.want
				if p, err := Build(tc.info, spec, Options{}); err != nil || !p.Move || p.Reason != want {
					t.Errorf("plan %+v, %v", p, err)
				}
			}
			if got != want {
				t.Errorf("got %q, want %q", got, want)
			}
		})
	}
}

func TestSkipInterlaced(t *testing.T) {
	v := video("mpeg2video", 720, 576)
	v.Fields = media.Fields{TopFirst: 300, Progressive: 10}
	wrongLabel := v
	wrongLabel.FieldOrder, wrongLabel.Fields = "tt", media.Fields{Progressive: 300}
	type rules = []v1alpha1.SkipRule
	mpeg2, other := []string{"mpeg2video"}, []string{"hevc"}
	for _, tc := range []struct {
		name  string
		v     media.Stream
		rules rules
		needs bool
		want  string
	}{
		{"interlaced", v, rules{{Interlaced: new(true)}}, true, "skip rule 1 matches: interlaced"},
		{"interlaced, wants the others", v, rules{{Interlaced: new(false)}}, true, ""},
		{"wrong label", wrongLabel, rules{{Interlaced: new(true)}}, true, ""},
		{"wrong label, wants it", wrongLabel, rules{{Codecs: mpeg2, Interlaced: new(false)}}, true, "skip rule 1 matches: mpeg2video, not interlaced"},
		{"the rest does not match", v, rules{{Codecs: other, Interlaced: new(true)}}, false, ""},
		{"another rule makes it unnecessary", v, rules{{Interlaced: new(true)}, {Codecs: mpeg2}}, false, "skip rule 2 matches: mpeg2video"},
		{"no rule about it", v, rules{{Codecs: other}}, false, ""},
	} {
		spec := load(t, "gameplay-h265")
		spec.Skip = tc.rules
		info := file(mib, tc.v)
		if got := NeedsPictures(info, tc.v, spec); got != tc.needs {
			t.Errorf("%s: needs pictures = %v", tc.name, got)
		}
		if got := skipReason(info, tc.v, spec); got != tc.want {
			t.Errorf("%s: got %q, want %q", tc.name, got, tc.want)
		}
		spec.Video.Interlaced = v1alpha1.InterlacedRefuse
		// Then the pictures always matter, unless a rule decides without them.
		if got, want := NeedsPictures(info, tc.v, spec), !strings.Contains(tc.want, "rule 2"); got != want {
			t.Errorf("%s with Refuse: needs pictures = %v", tc.name, got)
		}
	}
}
