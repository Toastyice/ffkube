package plan

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/Toastyice/ffkube/api/v1alpha1"
	"github.com/Toastyice/ffkube/internal/media"
	"github.com/Toastyice/ffkube/internal/profile"
)

func load(t *testing.T, name string) *v1alpha1.TranscodeProfileSpec {
	t.Helper()
	p, err := profile.Load("../../profiles/" + name + ".yaml")
	if err != nil {
		t.Fatal(err)
	}
	return &p.Spec
}

func video(codec string, w, h int) media.Stream {
	return media.Stream{Type: "video", Codec: codec, Width: w, Height: h}
}

func track(kind, codec, lang string) media.Stream {
	s := media.Stream{Type: kind, Codec: codec}
	if lang != "" {
		s.Tags = map[string]string{"language": lang}
	}
	return s
}

func file(size int64, streams ...media.Stream) *media.Info {
	for i := range streams {
		streams[i].Index = i
	}
	return &media.Info{Path: "in.mkv", Size: size, Streams: streams}
}

// summary renders outputs as "index:encoder".
func summary(p *Plan) string {
	var parts []string
	for _, o := range p.Outputs {
		parts = append(parts, string(rune('0'+o.Source.Index))+":"+o.Encoder)
	}
	return strings.Join(parts, " ")
}

func arg(p *Plan, flag string) string {
	args := p.Args("in", "out")
	if i := slices.Index(args, flag); i >= 0 {
		return args[i+1]
	}
	return ""
}

const mib = 1 << 20

func TestSkip(t *testing.T) {
	for _, tc := range []struct {
		name, profile, codec string
		size                 int64
		move                 bool
	}{
		{"small hevc", "anime-h265", "hevc", 499 * mib, true},
		{"hevc at the limit", "anime-h265", "hevc", 500 * mib, false},
		{"small h264", "anime-h265", "h264", 10 * mib, false},
		{"gameplay never skips", "gameplay-h265", "hevc", 10 * mib, false},
	} {
		p, err := Build(file(tc.size, video(tc.codec, 1920, 1080)), load(t, tc.profile), Options{})
		if err != nil {
			t.Fatal(err)
		}
		if p.Move != tc.move {
			t.Errorf("%s: move = %v", tc.name, p.Move)
		}
	}
}

func TestVideoSettings(t *testing.T) {
	for _, tc := range []struct {
		profile         string
		width           int
		crf, scale, pix string
	}{
		{"anime-h265", 3840, "22", "", "yuv420p10le"},
		{"anime-h265", 1920, "22", "", "yuv420p10le"},
		{"anime-h265", 1802, "22", "", "yuv420p10le"},
		{"anime-h265", 1801, "22", "crop=trunc(iw/2)*2:trunc(ih/2)*2:0:0", "yuv420p10le"},
		{"anime-h265", 1800, "20", "", "yuv420p10le"},
		{"anime-h265", 640, "20", "", "yuv420p10le"},
		{"gameplay-h265", 2560, "24", "scale=1920:-2", "yuv420p"},
		{"gameplay-h265", 1920, "24", "", "yuv420p"},
		{"gameplay-h265", 1280, "24", "", "yuv420p"},
	} {
		p, err := Build(file(900*mib, video("h264", tc.width, 1080)), load(t, tc.profile), Options{Threads: 7})
		if err != nil {
			t.Fatal(err)
		}
		if arg(p, "-crf") != tc.crf || arg(p, "-vf") != tc.scale || arg(p, "-pix_fmt") != tc.pix {
			t.Errorf("%s at %d: %v", tc.profile, tc.width, p.Args("in", "out"))
		}
		if !strings.Contains(arg(p, "-x265-params"), "pools=7") {
			t.Error("thread limit is missing")
		}
	}
}

func TestTracks(t *testing.T) {
	v := video("h264", 1920, 1080)
	dtsMA := track("audio", "dts", "jpn")
	dtsMA.Profile = "DTS-HD MA + DTS:X"
	cover := video("mjpeg", 600, 900)
	cover.Disposition = map[string]int{"attached_pic": 1}

	for _, tc := range []struct {
		name, profile string
		streams       []media.Stream
		want          string
		warn          string
	}{
		{"keeps Japanese only", "anime-h265",
			[]media.Stream{v, track("audio", "ac3", "eng"), track("audio", "ac3", "jpn")}, "0:libx265 2:copy", ""},
		{"language spellings", "anime-h265",
			[]media.Stream{v, track("audio", "ac3", "ja"), track("audio", "ac3", "JPN"), track("audio", "ac3", "ja-JP")}, "0:libx265 1:copy 2:copy 3:copy", ""},
		{"no Japanese tag keeps all audio", "anime-h265",
			[]media.Stream{v, track("audio", "ac3", ""), track("audio", "ac3", "eng")}, "0:libx265 1:copy 2:copy", "keeping all audio"},
		{"converts only the lossless track", "anime-h265",
			[]media.Stream{v, track("audio", "flac", "jpn"), track("audio", "ac3", "jpn")}, "0:libx265 1:aac 2:copy", ""},
		{"more lossless formats", "anime-h265",
			[]media.Stream{v, dtsMA, track("audio", "truehd", "jpn"), track("audio", "dts", "jpn")}, "0:libx265 1:aac 2:aac 3:copy", ""},
		{"English and untagged subtitles", "anime-h265",
			[]media.Stream{v, track("audio", "aac", "jpn"), track("subtitle", "ass", "ger"), track("subtitle", "ass", "en"), track("subtitle", "subrip", "")}, "0:libx265 1:copy 3:copy 4:copy", ""},
		{"fonts stay, cover art goes", "anime-h265",
			[]media.Stream{v, track("audio", "aac", "jpn"), cover, track("attachment", "ttf", "")}, "0:libx265 1:copy 3:copy", ""},
		{"a subtitle MKV cannot store goes with a warning", "gameplay-h265",
			[]media.Stream{v, track("audio", "aac", ""), track("subtitle", "eia_608", "")}, "0:libx265 1:copy", "cannot store"},
		{"unmarked cover art", "gameplay-h265",
			[]media.Stream{video("mjpeg", 600, 900), v, track("audio", "aac", "")}, "1:libx265 2:copy", ""},
		{"gameplay keeps every track", "gameplay-h265",
			[]media.Stream{v, track("audio", "aac", ""), track("audio", "pcm_s16le", "eng"), track("subtitle", "mov_text", "ger"), track("data", "", "")}, "0:libx265 1:copy 2:aac 3:srt", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, err := Build(file(900*mib, tc.streams...), load(t, tc.profile), Options{})
			if err != nil {
				t.Fatal(err)
			}
			if got := summary(p); got != tc.want {
				t.Errorf("got %q, want %q", got, tc.want)
			}
			if warnings := strings.Join(p.Warning, " "); (tc.warn == "") != (warnings == "") || !strings.Contains(warnings, tc.warn) {
				t.Errorf("warnings %q, want %q", warnings, tc.warn)
			}
			if len(p.Outputs)+len(p.Dropped) != len(tc.streams) {
				t.Errorf("%d kept and %d dropped do not add up to %d", len(p.Outputs), len(p.Dropped), len(tc.streams))
			}
		})
	}
}

func TestAudioRules(t *testing.T) {
	sound := func(codec, layout string, channels int) media.Stream {
		s := track("audio", codec, "jpn")
		s.ChannelLayout, s.Channels = layout, channels
		return s
	}
	const mix = ":rematrix_maxval=1"
	for _, tc := range []struct {
		name  string
		s     media.Stream
		to    v1alpha1.AudioEncodeSpec
		want  string // empty means copied
		count int
	}{
		{"stereo", sound("flac", "stereo", 2), v1alpha1.AudioEncodeSpec{Codec: "aac", Bitrate: "128k", SurroundBitrate: "320k"}, "aac -b:{n} 128k", 2},
		{"surround", sound("flac", "5.1(side)", 6), v1alpha1.AudioEncodeSpec{Codec: "aac", Bitrate: "128k", SurroundBitrate: "320k"}, "aac -b:{n} 320k", 6},
		{"surround without its own bitrate", sound("flac", "5.1", 6), v1alpha1.AudioEncodeSpec{Codec: "aac", Bitrate: "128k"}, "aac -b:{n} 128k", 6},
		{"stereo, not mixed", sound("flac", "stereo", 2), v1alpha1.AudioEncodeSpec{Codec: "aac", Bitrate: "128k", MaxChannels: 2}, "aac -b:{n} 128k", 2},
		{"mixed to stereo", sound("flac", "5.1", 6), v1alpha1.AudioEncodeSpec{Codec: "aac", Bitrate: "128k", MaxChannels: 2}, "aac -filter:{n} aresample=out_chlayout=stereo" + mix + " -b:{n} 128k", 2},
		{"mixed to 5.1", sound("flac", "7.1", 8), v1alpha1.AudioEncodeSpec{Codec: "opus", Bitrate: "128k", SurroundBitrate: "300k", MaxChannels: 6}, "libopus -filter:{n} aresample=out_chlayout=5.1" + mix + " -b:{n} 300k", 6},
		{"ac3 has no 7.1", sound("flac", "7.1", 8), v1alpha1.AudioEncodeSpec{Codec: "ac3", Bitrate: "900k"}, "ac3 -filter:{n} aresample=out_chlayout=5.1" + mix + " -b:{n} 640k", 6},
		{"opus stereo", sound("flac", "stereo", 2), v1alpha1.AudioEncodeSpec{Codec: "opus", Bitrate: "128k"}, "libopus -filter:{n} aresample=out_chlayout=stereo" + mix + " -b:{n} 128k", 2},
		{"opus with side speakers", sound("dts", "5.1(side)", 6), v1alpha1.AudioEncodeSpec{Codec: "opus", Bitrate: "256k"}, "libopus -filter:{n} aresample=out_chlayout=5.1" + mix + " -b:{n} 256k", 6},
		{"opus mono limit", sound("flac", "mono", 1), v1alpha1.AudioEncodeSpec{Codec: "opus", Bitrate: "99999999999999999999k"}, "libopus -filter:{n} aresample=out_chlayout=mono" + mix + " -b:{n} 256k", 1},
		{"unknown channels", sound("flac", "", 0), v1alpha1.AudioEncodeSpec{Codec: "opus", Bitrate: "128k"}, "libopus -b:{n} 128k", 0},
		{"flac", sound("truehd", "5.1(side)", 6), v1alpha1.AudioEncodeSpec{Codec: "flac"}, "flac", 6},
		{"already flac", sound("flac", "5.1(side)", 6), v1alpha1.AudioEncodeSpec{Codec: "flac"}, "", 0},
		{"already flac, but too many", sound("flac", "5.1(side)", 6), v1alpha1.AudioEncodeSpec{Codec: "flac", MaxChannels: 2}, "flac -filter:{n} aresample=out_chlayout=stereo" + mix, 2},
		{"already ac3", sound("ac3", "5.1(side)", 6), v1alpha1.AudioEncodeSpec{Codec: "ac3", Bitrate: "640k", MaxChannels: 6}, "", 0},
		{"lossy codec that is not listed", sound("mp3", "stereo", 2), v1alpha1.AudioEncodeSpec{Codec: "opus", Bitrate: "128k"}, "", 0},
	} {
		spec := load(t, "anime-h265")
		spec.Audio = v1alpha1.AudioSpec{ConvertLossless: &tc.to,
			ConvertLossy: &v1alpha1.AudioLossySpec{From: []v1alpha1.LossyAudioCodec{"dts", "ac3"}, AudioEncodeSpec: tc.to}}
		p, err := Build(file(900*mib, video("h264", 1920, 1080), tc.s), spec, Options{})
		if err != nil {
			t.Fatal(err)
		}
		o := p.Outputs[1]
		if tc.want == "" {
			if !o.Copied() {
				t.Errorf("%s: not copied: %+v", tc.name, o)
			}
			continue
		}
		if got := strings.Join(append([]string{o.Encoder}, o.Args...), " "); got != tc.want || o.Channels != tc.count || o.Codec != tc.to.Codec {
			t.Errorf("%s: got %q with %d channels, want %q with %d", tc.name, got, o.Channels, tc.want, tc.count)
		}
	}
}

func TestAddStereo(t *testing.T) {
	sound := func(codec, lang, title string, channels int, flags ...string) media.Stream {
		s := track("audio", codec, lang)
		s.Channels, s.Disposition = channels, map[string]int{}
		if title != "" {
			s.Tags["title"] = title
		}
		for _, f := range flags {
			s.Disposition[f] = 1
		}
		return s
	}
	v := video("h264", 1920, 1080)
	for _, tc := range []struct {
		name    string
		streams []media.Stream
		want    string
	}{
		{"surround", []media.Stream{sound("ac3", "eng", "", 6)}, "1:copy 1:aac"},
		{"stereo", []media.Stream{sound("ac3", "eng", "", 2)}, "1:copy"},
		{"mono", []media.Stream{sound("ac3", "eng", "", 1), sound("ac3", "eng", "", 6)}, "1:copy 2:copy"},
		{"stereo comes later", []media.Stream{sound("ac3", "eng", "", 6), sound("aac", "en", "", 2)}, "1:copy 2:copy"},
		{"stereo in another language", []media.Stream{sound("ac3", "eng", "", 6), sound("aac", "ger", "", 2)}, "1:copy 1:aac 2:copy"},
		{"two of the same language", []media.Stream{sound("eac3", "eng", "", 8), sound("ac3", "eng", "", 6)}, "1:copy 1:aac 2:copy"},
		{"two languages", []media.Stream{sound("ac3", "eng", "", 6), sound("ac3", "ger", "", 6)}, "1:copy 1:aac 2:copy 2:aac"},
		{"commentary by title", []media.Stream{sound("ac3", "eng", "", 6), sound("aac", "eng", "Director's Commentary", 2)}, "1:copy 1:aac 2:copy"},
		{"German commentary", []media.Stream{sound("ac3", "ger", "", 6), sound("aac", "ger", "Audiokommentar", 2)}, "1:copy 1:aac 2:copy"},
		{"commentary by flag", []media.Stream{sound("ac3", "eng", "", 6), sound("aac", "eng", "", 2, "comment")}, "1:copy 1:aac 2:copy"},
		{"audio description", []media.Stream{sound("ac3", "eng", "", 6), sound("aac", "eng", "", 2, "visual_impaired")}, "1:copy 1:aac 2:copy"},
		{"surround commentary", []media.Stream{sound("ac3", "eng", "Commentary", 6), sound("ac3", "eng", "", 6)}, "1:copy 2:copy 2:aac"},
		{"converted surround", []media.Stream{sound("flac", "eng", "", 8)}, "1:libopus 1:aac"},
		{"language that is removed", []media.Stream{sound("ac3", "eng", "", 6), sound("ac3", "fre", "", 6)}, "1:copy 1:aac"},
		{"unknown channels", []media.Stream{sound("ac3", "eng", "", 0)}, "1:copy"},
	} {
		spec := load(t, "anime-h265")
		spec.Audio = v1alpha1.AudioSpec{KeepLanguages: []string{"eng", "ger"}, AddStereo: &v1alpha1.AudioStereoSpec{Codec: "aac", Bitrate: "160k"},
			ConvertLossless: &v1alpha1.AudioEncodeSpec{Codec: "opus", Bitrate: "320k", MaxChannels: 6}}
		p, err := Build(file(900*mib, append([]media.Stream{v}, tc.streams...)...), spec, Options{})
		if err != nil {
			t.Fatal(err)
		}
		if got := summary(p); got != "0:libx265 "+tc.want {
			t.Errorf("%s: got %q, want %q", tc.name, got, tc.want)
		}
	}

	// A track that the profile itself mixes to stereo is enough.
	spec := load(t, "anime-h265")
	spec.Audio = v1alpha1.AudioSpec{AddStereo: &v1alpha1.AudioStereoSpec{Codec: "aac", Bitrate: "160k"},
		ConvertLossless: &v1alpha1.AudioEncodeSpec{Codec: "opus", Bitrate: "128k", MaxChannels: 2}}
	p, err := Build(file(900*mib, v, sound("flac", "eng", "", 6)), spec, Options{})
	if err != nil || summary(p) != "0:libx265 1:libopus" {
		t.Errorf("mixed already: %v, %v", summary(p), err)
	}
	// Later tracks move back by one, and their options must follow.
	spec.Audio.ConvertLossless.MaxChannels = 0
	p, err = Build(file(900*mib, v, sound("flac", "eng", "", 6), sound("flac", "ger", "", 2)), spec, Options{})
	if err != nil || arg(p, "-b:1") != "128k" || arg(p, "-b:2") != "160k" || arg(p, "-b:3") != "128k" || arg(p, "-disposition:2") != "-default" {
		t.Errorf("%v, %v", p.Args("in", "out"), err)
	}
}

// Each kind of track has its own rule. DTS-HD MA has the same codec name as DTS.
func TestLosslessAndLossyRules(t *testing.T) {
	dts, dtsMA := track("audio", "dts", "jpn"), track("audio", "dts", "jpn")
	dtsMA.Profile = "DTS-HD MA"
	spec := load(t, "anime-h265")
	spec.Audio.ConvertLossy = &v1alpha1.AudioLossySpec{From: []v1alpha1.LossyAudioCodec{"dts"}, AudioEncodeSpec: v1alpha1.AudioEncodeSpec{Codec: "opus", Bitrate: "128k"}}
	in := file(900*mib, video("h264", 1920, 1080), dts, dtsMA)
	for want, lossless := range map[string]*v1alpha1.AudioEncodeSpec{"0:libx265 1:libopus 2:aac": spec.Audio.ConvertLossless, "0:libx265 1:libopus 2:copy": nil} {
		spec.Audio.ConvertLossless = lossless
		p, err := Build(in, spec, Options{})
		if err != nil {
			t.Fatal(err)
		}
		if got := summary(p); got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}
}

func TestMP4(t *testing.T) {
	v := video("hevc", 1920, 1080)
	dtsMA := track("audio", "dts", "jpn")
	dtsMA.Profile = "DTS-HD MA"
	aac := track("audio", "aac", "ja")
	for _, tc := range []struct {
		name    string
		streams []media.Stream
		convert bool // lossless audio
		want    string
		warn    string // or the error, if want is empty
	}{
		{"copies common audio", []media.Stream{v, aac, track("audio", "eac3", "jpn"), track("audio", "dts", "jpn")}, false, "0:libx265 1:copy 2:copy 3:copy", ""},
		{"converts lossless audio", []media.Stream{v, track("audio", "truehd", "jpn"), dtsMA}, true, "0:libx265 1:aac 2:aac", ""},
		{"lossless audio without a rule", []media.Stream{v, track("audio", "truehd", "jpn")}, false, "", "audio.convertLossless"},
		{"DTS-HD without a rule", []media.Stream{v, dtsMA}, false, "", "audio.convertLossless"},
		{"lossy audio it cannot store", []media.Stream{v, track("audio", "mp2", "jpn")}, true, "", "audio.convertLossy"},
		{"audio that is dropped anyway", []media.Stream{v, aac, track("audio", "mp2", "eng")}, true, "0:libx265 1:copy", ""},
		{"text subtitles", []media.Stream{v, aac, track("subtitle", "subrip", "eng"), track("subtitle", "mov_text", "eng")}, true, "0:libx265 1:copy 2:mov_text 3:copy", ""},
		{"styled subtitles", []media.Stream{v, aac, track("subtitle", "ass", "eng")}, true, "0:libx265 1:copy 2:mov_text", "loses fonts"},
		{"picture subtitles", []media.Stream{v, aac, track("subtitle", "hdmv_pgs_subtitle", "eng")}, true, "0:libx265 1:copy", "was removed, because MP4 cannot store it"},
		{"fonts", []media.Stream{v, aac, track("attachment", "ttf", "")}, true, "0:libx265 1:copy", ""},
		{"language without a code of three letters", []media.Stream{v, track("audio", "aac", "tlh-x")}, true, "0:libx265 1:copy", ""},
		{"unknown short language", []media.Stream{v, track("audio", "aac", "xx")}, true, "0:libx265 1:copy", `cannot store "xx"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			spec := load(t, "anime-h265")
			spec.Container = v1alpha1.ContainerMP4
			if !tc.convert {
				spec.Audio.ConvertLossless = nil
			}
			if strings.Contains(tc.name, "language") {
				spec.Audio.KeepLanguages = nil
			}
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
			if len(p.Outputs)+len(p.Dropped) != len(tc.streams) {
				t.Errorf("%d kept and %d dropped do not add up to %d", len(p.Outputs), len(p.Dropped), len(tc.streams))
			}
			if p.Extension() != ".mp4" || arg(p, "-f") != "mp4" || arg(p, "-tag:0") != "hvc1" || arg(p.KeepVideo("x"), "-tag:0") != "hvc1" {
				t.Errorf("%v", p.Args("in", "out"))
			}
		})
	}
}

func TestInterlaced(t *testing.T) {
	const top, bottom = "bwdif=mode=send_frame:deint=all:parity=tff", "bwdif=mode=send_frame:deint=all:parity=bff"
	for _, tc := range []struct {
		name   string
		label  string
		fields media.Fields
		want   string // filter before scaling; empty if not interlaced
		warn   bool
	}{
		{"normal", "progressive", media.Fields{Progressive: 400}, "", false},
		{"nothing moves", "", media.Fields{}, "", false},
		{"fine patterns", "progressive", media.Fields{TopFirst: 190, BottomFirst: 160, Progressive: 50}, "", false},
		{"fine patterns with a wrong label", "tt", media.Fields{TopFirst: 304, BottomFirst: 148, Progressive: 100}, "", false},
		{"noisy", "tt", media.Fields{TopFirst: 220, Progressive: 130}, top, false},
		{"top first", "tb", media.Fields{TopFirst: 390, Progressive: 5}, top, false},
		{"bottom first", "bt", media.Fields{BottomFirst: 400}, bottom, false},
		{"without a label", "progressive", media.Fields{TopFirst: 300, Progressive: 90}, top, false},
		{"the label names the wrong half", "tt", media.Fields{BottomFirst: 400}, bottom, false},
		{"labelled, but whole pictures", "tt", media.Fields{TopFirst: 12, Progressive: 380}, "", false},
		{"labelled, some of both", "tt", media.Fields{TopFirst: 100, Progressive: 300}, "bwdif=mode=send_frame:deint=all:parity=auto", false},
		{"labelled, nothing moves", "bb", media.Fields{}, "bwdif=mode=send_frame:deint=all:parity=auto", false},
		{"some of both without a label", "progressive", media.Fields{TopFirst: 100, Progressive: 300}, "", true},
		{"a few frames prove nothing", "progressive", media.Fields{TopFirst: 9}, "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			v := video("h264", 2560, 1080)
			v.FieldOrder, v.Fields = tc.label, tc.fields
			in := file(900*mib, v, track("audio", "aac", ""))
			spec := load(t, "gameplay-h265")
			p, err := Build(in, spec, Options{})
			if err != nil || arg(p, "-vf") != "scale=1920:-2" || (len(p.Warning) > 0) != v.LabelledInterlaced() {
				t.Errorf("by default: got %+v, %v", p, err)
			}
			spec.Video.Interlaced = v1alpha1.InterlacedRefuse
			if _, err := Build(in, spec, Options{}); errors.Is(err, ErrUnsupported) != (tc.want != "") {
				t.Errorf("Refuse: got %v", err)
			}
			spec.Video.Interlaced = v1alpha1.InterlacedDeinterlace
			p, err = Build(in, spec, Options{})
			if err != nil {
				t.Fatal(err)
			}
			want := "scale=1920:-2,setfield=prog"
			if tc.want != "" {
				want = tc.want + "," + want
			}
			if got := arg(p, "-vf"); got != want || p.Deinterlaced != (tc.want != "") {
				t.Errorf("got %s, want %s", got, want)
			}
			if (len(p.Warning) > 0) != tc.warn {
				t.Errorf("warnings %q", p.Warning)
			}
			in.Streams[0].SideData = []media.SideData{{Rotation: 180}}
			if _, err := Build(in, spec, Options{}); errors.Is(err, ErrUnsupported) != (tc.want != "") {
				t.Errorf("rotated: got %v", err)
			}
		})
	}
}

func TestDeinterlaceOutput(t *testing.T) {
	v := video("mpeg2video", 720, 480)
	v.AvgFrameRate = "30000/1001"
	v.Fields = media.Fields{TopFirst: 390, RepeatedTop: 78, RepeatedBottom: 76}
	tv := v
	tv.Fields.RepeatedTop, tv.Fields.RepeatedBottom = 0, 0
	half := v // half film, half TV
	half.Fields.RepeatedTop, half.Fields.RepeatedBottom = 39, 38
	pal := v
	pal.AvgFrameRate = "25/1"
	normal := video("mpeg2video", 720, 480)
	const film = "fieldmatch=order=tff:combmatch=full,bwdif=mode=send_frame:deint=interlaced:parity=tff,decimate"
	for _, tc := range []struct {
		name   string
		video  media.Stream
		output v1alpha1.DeinterlaceOutput
		want   string // empty if refused
		frames int64  // for 1000
	}{
		{"same", v, "SameRate", "bwdif=mode=send_frame:deint=all:parity=tff", 1000},
		{"double", tv, "DoubleRate", "bwdif=mode=send_field:deint=all:parity=tff", 2000},
		{"film", v, "RestoreFilm", film, 800},
		{"tv is not film", tv, "RestoreFilm", "", 0},
		{"half film", half, "RestoreFilm", "", 0},
		{"other frame rate", pal, "RestoreFilm", "", 0},
		{"not interlaced", normal, "RestoreFilm", "setfield=prog", 1000},
	} {
		spec := load(t, "gameplay-h265")
		spec.Video.Interlaced = v1alpha1.InterlacedDeinterlace
		spec.Video.Deinterlace = &v1alpha1.DeinterlaceSpec{Filter: "bwdif", Output: tc.output}
		p, err := Build(file(900*mib, tc.video), spec, Options{})
		if tc.want == "" {
			if !errors.Is(err, ErrUnsupported) {
				t.Errorf("%s: got %v", tc.name, err)
			}
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		if got := arg(p, "-vf"); !strings.HasPrefix(got, tc.want) || p.Frames(1000) != tc.frames || p.KeepVideo("x").Frames(1000) != 1000 {
			t.Errorf("%s: got %s and %d frames", tc.name, got, p.Frames(1000))
		}
	}
}

func TestDeinterlaceFilters(t *testing.T) {
	v := video("mpeg2video", 720, 576)
	v.Fields.BottomFirst = 400
	for filter, want := range map[v1alpha1.DeinterlaceFilter]string{
		"bwdif": "send_frame", "yadif": "send_frame", "w3fdif": "frame", "estdif": "frame",
	} {
		spec := load(t, "gameplay-h265")
		spec.Video.Interlaced = v1alpha1.InterlacedDeinterlace
		spec.Video.Deinterlace = &v1alpha1.DeinterlaceSpec{Filter: filter}
		p, err := Build(file(900*mib, v), spec, Options{})
		if err != nil {
			t.Fatal(err)
		}
		if got, want := arg(p, "-vf"), string(filter)+"=mode="+want+":deint=all:parity=bff,setfield=prog"; got != want {
			t.Errorf("got %s, want %s", got, want)
		}
	}
}

func TestUnsupportedSubtitles(t *testing.T) {
	v, aac := video("h264", 1920, 1080), track("audio", "aac", "jpn")
	for _, tc := range []struct {
		name      string
		container v1alpha1.Container
		subtitle  media.Stream
		refused   bool
	}{
		{"pictures in mp4", "mp4", track("subtitle", "hdmv_pgs_subtitle", "eng"), true},
		{"pictures in mkv", "mkv", track("subtitle", "hdmv_pgs_subtitle", "eng"), false},
		{"not even mkv", "mkv", track("subtitle", "eia_608", "eng"), true},
		{"text in mp4", "mp4", track("subtitle", "subrip", "eng"), false},
		{"a language that is not wanted", "mp4", track("subtitle", "hdmv_pgs_subtitle", "ger"), false},
	} {
		spec := load(t, "anime-h265")
		spec.Container, spec.Subtitles.WhenUnsupported = tc.container, v1alpha1.UnsupportedFail
		_, err := Build(file(900*mib, v, aac, tc.subtitle), spec, Options{})
		if errors.Is(err, ErrUnsupported) != tc.refused || (err != nil) != tc.refused {
			t.Errorf("%s: got %v, want refused = %v", tc.name, err, tc.refused)
		}
	}
}

func TestUnsupported(t *testing.T) {
	strict := load(t, "anime-h265")
	strict.Audio.WhenNoMatch = v1alpha1.NoMatchFail
	v := video("h264", 1920, 1080)
	hdr := video("hevc", 3840, 2160)
	hdr.Transfer = "smpte2084"
	for name, in := range map[string]*media.Info{
		"no video":     file(1, track("audio", "aac", "jpn")),
		"two videos":   file(1, v, v),
		"hdr":          file(900*mib, hdr),
		"strict audio": file(1, v, track("audio", "aac", "eng")),
	} {
		if _, err := Build(in, strict, Options{}); !errors.Is(err, ErrUnsupported) {
			t.Errorf("%s: got %v", name, err)
		}
	}
	keep := load(t, "anime-h265")
	keep.Video.HDR = v1alpha1.HDRKeep
	if _, err := Build(file(900*mib, hdr), keep, Options{}); err != nil {
		t.Errorf("HDR10 with hdr: Keep: %v", err)
	}
	plus := hdr
	plus.FrameData = []media.SideData{{Type: "HDR Dynamic Metadata SMPTE2094-40 (HDR10+)"}}
	hlg := video("hevc", 3840, 2160)
	hlg.Transfer = "arib-std-b67"
	for _, v := range []media.Stream{plus, hlg} {
		if _, err := Build(file(900*mib, v), keep, Options{}); !errors.Is(err, ErrUnsupported) {
			t.Errorf("%s with hdr: Keep: got %v", v.HDR(), err)
		}
	}
	for _, v := range []media.Stream{hdr, plus, hlg} {
		if v.HDR() == "HDR10+" {
			v.Transfer = "smpte2084"
		}
		normal := load(t, "anime-h265")
		normal.Video.HDR = v1alpha1.HDRToneMap
		if p, err := Build(file(900*mib, v), normal, Options{}); err != nil || !p.ToneMapped {
			t.Errorf("%s with hdr: ToneMap: got %v", v.HDR(), err)
		}
	}
	// Moving a file does not change it.
	if p, err := Build(file(1, hdr), strict, Options{}); err != nil || !p.Move {
		t.Errorf("small HDR file: %+v, %v", p, err)
	}
}

func TestStaleStatisticsAreCleared(t *testing.T) {
	v := video("h264", 1920, 1080)
	v.Tags = map[string]string{"BPS-eng": "1", "NUMBER_OF_BYTES": "2", "title": "keep me"}
	p, err := Build(file(1, v), load(t, "anime-h265"), Options{})
	if err != nil {
		t.Fatal(err)
	}
	cmd := strings.Join(p.Args("in", "out"), " ")
	if !strings.Contains(cmd, "BPS-eng= ") || !strings.Contains(cmd, "NUMBER_OF_BYTES= ") || strings.Contains(cmd, "title=") {
		t.Error(cmd)
	}
}

func TestKeepVideoDoesNotChangeTheOriginalPlan(t *testing.T) {
	p, _ := Build(file(900*mib, video("hevc", 1920, 1080)), load(t, "gameplay-h265"), Options{})
	if k := p.KeepVideo("x"); !k.Video().Copied() || p.Video().Copied() {
		t.Error("wrong plan changed")
	}
}

func TestX265Options(t *testing.T) {
	off, on, frames := false, true, int32(0)
	for _, tc := range []struct {
		name string
		set  func(*v1alpha1.X265Spec)
		want string
	}{
		{"nothing set", func(*v1alpha1.X265Spec) {}, ""},
		{"everything set", func(x *v1alpha1.X265Spec) {
			x.AQMode, x.AQStrength, x.PsyRd, x.PsyRdoq = v1alpha1.X265AQAutoVarianceDark, "0.8", "1.5", "2"
			x.Deblock = &v1alpha1.X265Deblock{TC: -1, Beta: 2}
			x.SAO, x.StrongIntraSmoothing, x.BFrames = &off, &on, &frames
		}, ":aq-mode=3:aq-strength=0.8:psy-rd=1.5:psy-rdoq=2:deblock=-1,2:sao=0:strong-intra-smoothing=1:bframes=0"},
		{"aq off", func(x *v1alpha1.X265Spec) { x.AQMode = v1alpha1.X265AQDisabled }, ":aq-mode=0"},
	} {
		spec := load(t, "anime-h265")
		tc.set(spec.Video.X265)
		p, err := Build(file(900*mib, video("h264", 1920, 1080)), spec, Options{Threads: 7})
		if err != nil {
			t.Fatal(err)
		}
		if got, want := arg(p, "-x265-params"), "log-level=error:pools=7"+tc.want; got != want {
			t.Errorf("%s: got %q, want %q", tc.name, got, want)
		}
	}
}

func TestSVTAV1Options(t *testing.T) {
	for _, tc := range []struct {
		name string
		set  func(*v1alpha1.SVTAV1Spec)
		want string
	}{
		{"nothing set", func(*v1alpha1.SVTAV1Spec) {}, ""},
		{"everything set", func(x *v1alpha1.SVTAV1Spec) {
			x.Tune, x.FilmGrain = v1alpha1.SVTAV1TuneVQ, &v1alpha1.SVTAV1FilmGrain{Level: 8, Denoise: true}
			x.VarianceBoost, x.LuminanceBias, x.ACBias, x.Sharpness, x.FastDecode = 3, 10, "1.5", -2, 1
		}, ":tune=0:film-grain=8:film-grain-denoise=1:enable-variance-boost=1:variance-boost-strength=3:luminance-qp-bias=10:ac-bias=1.5:sharpness=-2:fast-decode=1"},
	} {
		spec := av1Spec(t)
		tc.set(spec.Video.SVTAV1)
		p, err := Build(file(900*mib, video("h264", 1920, 1080)), spec, Options{Threads: 7})
		if err != nil {
			t.Fatal(err)
		}
		if got, want := arg(p, "-svtav1-params"), "lp=4"+tc.want; got != want {
			t.Errorf("%s: got %q, want %q", tc.name, got, want)
		}
		if v := p.Video(); v.Encoder != "libsvtav1" || v.Codec != "av1" || arg(p, "-preset") != "5" || arg(p, "-crf") != "30" ||
			arg(p, "-pix_fmt") != "yuv420p10le" || slices.Contains(v.Args, "-g") {
			t.Errorf("%s: %+v", tc.name, v)
		}
	}
}

func av1Spec(t *testing.T) *v1alpha1.TranscodeProfileSpec {
	spec := load(t, "anime-h265")
	spec.Video.X265 = nil
	spec.Video.SVTAV1 = &v1alpha1.SVTAV1Spec{Preset: 5, CRF: []v1alpha1.CRFRule{{MinWidth: 1801, Value: 30}, {Value: 27}}}
	return spec
}

func TestSVTAV1Parallelism(t *testing.T) {
	for threads, want := range map[int]string{0: "1", 1: "1", 2: "2", 3: "3", 4: "3", 5: "4", 8: "4", 9: "5", 16: "5", 17: "6", 128: "6"} {
		p, err := Build(file(900*mib, video("h264", 1920, 1080)), av1Spec(t), Options{Threads: threads})
		if err != nil {
			t.Fatal(err)
		}
		if got := arg(p, "-svtav1-params"); got != "lp="+want {
			t.Errorf("%d threads: got %s, want level %s", threads, got, want)
		}
	}
}

// The profile has seconds, but the encoder counts the frames of the result.
func TestKeyframeDistance(t *testing.T) {
	for _, tc := range []struct {
		rate   string
		output v1alpha1.DeinterlaceOutput
		want   string
	}{
		{"24000/1001", "", "120"},
		{"60/1", "", "300"},
		{"0/0", "", "125"},
		{"", "", "125"},
		{"30000/1001", v1alpha1.DeinterlaceSameRate, "150"},
		{"30000/1001", v1alpha1.DeinterlaceDoubleRate, "300"},
		{"30000/1001", v1alpha1.DeinterlaceRestoreFilm, "120"},
	} {
		spec := av1Spec(t)
		spec.Video.SVTAV1.KeyframeSeconds = 5
		v := video("h264", 720, 480)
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
		if got := arg(p, "-g"); got != tc.want {
			t.Errorf("%s %s: got %s, want %s", tc.rate, tc.output, got, tc.want)
		}
	}
}

func vp9Spec(t *testing.T) *v1alpha1.TranscodeProfileSpec {
	spec := load(t, "anime-h265")
	spec.Video.X265 = nil
	spec.Video.VP9 = &v1alpha1.VP9Spec{Speed: 2, CRF: []v1alpha1.CRFRule{{MinWidth: 1801, Value: 33}, {Value: 31}}}
	return spec
}

func TestVP9Options(t *testing.T) {
	// Constant quality needs the bitrate 0, and all of these are set for every file.
	const always = "-deadline good -cpu-used 2 -crf 33 -b:0 0 -pix_fmt yuv420p10le -threads:0 6 -row-mt 1 -lag-in-frames 0 -tile-columns 3"
	for _, tc := range []struct {
		name string
		set  func(*v1alpha1.VP9Spec)
		want string
	}{
		{"nothing set", func(*v1alpha1.VP9Spec) {}, ""},
		{"everything set", func(x *v1alpha1.VP9Spec) {
			x.TuneContent, x.AQMode, x.Sharpness, x.KeyframeSeconds = v1alpha1.VP9TuneContentFilm, v1alpha1.VP9AQVariance, 3, 4
		}, " -g 100 -tune-content film -aq-mode 1 -sharpness 3"},
		{"the other aq mode", func(x *v1alpha1.VP9Spec) { x.AQMode = v1alpha1.VP9AQComplexity }, " -aq-mode 2"},
	} {
		spec := vp9Spec(t)
		tc.set(spec.Video.VP9)
		v := video("h264", 3840, 2160)
		v.AvgFrameRate = "25/1"
		p, err := Build(file(900*mib, v), spec, Options{Threads: 6})
		if err != nil {
			t.Fatal(err)
		}
		args := strings.Join(p.Args("in", "out"), " ")
		if want := "-c:0 libvpx-vp9 " + always + tc.want + " -f matroska "; !strings.Contains(args, want) {
			t.Errorf("%s: got %s, want %s", tc.name, args, want)
		}
		if v := p.Video(); v.Encoder != "libvpx-vp9" || v.Codec != "vp9" || v.Reason != "crf 33 for width 3840" {
			t.Errorf("%s: %+v", tc.name, v)
		}
	}
}

// More than 16 threads make the encoder print a warning for every file.
func TestVP9Threads(t *testing.T) {
	for threads, want := range map[int]string{0: "1", 1: "1", 2: "2", 6: "6", 16: "16", 17: "16", 128: "16"} {
		p, err := Build(file(900*mib, video("h264", 1920, 1080)), vp9Spec(t), Options{Threads: threads})
		if err != nil {
			t.Fatal(err)
		}
		if got := arg(p, "-threads:0"); got != want || arg(p, "-row-mt") != "1" {
			t.Errorf("%d threads: got %s, want %s", threads, got, want)
		}
	}
}

// Tiles depend on the width of the result, not of the source. The limits up to
// 2048 were measured: the encoder gives the same video for a higher number, and
// another one for a lower number.
func TestVP9TileColumns(t *testing.T) {
	for _, tc := range []struct {
		width, height int
		maxWidth      int32
		want          string
	}{
		{320, 180, 0, "0"},
		{448, 252, 0, "0"},
		{449, 252, 0, "0"}, // cropped to 448
		{450, 254, 0, "1"},
		{854, 480, 0, "1"},
		{1022, 574, 0, "2"},
		{1920, 1080, 0, "2"},
		{1984, 1116, 0, "2"},
		{2048, 1152, 0, "3"},
		{3840, 2160, 0, "3"},
		{4096, 2160, 0, "4"},
		{8192, 4320, 0, "5"},
		{16384, 8640, 0, "6"},
		{32768, 8640, 0, "6"}, // the format has no more
		{3840, 2160, 1920, "2"},
		{1920, 1080, 854, "1"},
		{1920, 1080, 320, "0"},
		{320, 180, 1920, "0"}, // never enlarged
	} {
		spec := vp9Spec(t)
		spec.Video.MaxWidth = tc.maxWidth
		p, err := Build(file(900*mib, video("h264", tc.width, tc.height)), spec, Options{Threads: 4})
		if err != nil {
			t.Fatal(err)
		}
		if got := arg(p, "-tile-columns"); got != tc.want {
			t.Errorf("%dx%d, at most %d wide: got %s, want %s", tc.width, tc.height, tc.maxWidth, got, tc.want)
		}
	}
}

func TestVP9KeyframeDistance(t *testing.T) {
	for _, tc := range []struct {
		rate    string
		seconds int32
		output  v1alpha1.DeinterlaceOutput
		want    string
	}{
		{"24000/1001", 0, "", ""},
		{"24000/1001", 5, "", "120"},
		{"", 5, "", "125"},
		{"30000/1001", 2, v1alpha1.DeinterlaceDoubleRate, "120"},
	} {
		spec := vp9Spec(t)
		spec.Video.VP9.KeyframeSeconds = tc.seconds
		v := video("h264", 720, 480)
		v.AvgFrameRate = tc.rate
		if tc.output != "" {
			spec.Video.Interlaced = v1alpha1.InterlacedDeinterlace
			spec.Video.Deinterlace = &v1alpha1.DeinterlaceSpec{Filter: v1alpha1.DeinterlaceBwdif, Output: tc.output}
			v.Fields = media.Fields{TopFirst: 100}
		}
		p, err := Build(file(900*mib, v), spec, Options{Threads: 4})
		if err != nil {
			t.Fatal(err)
		}
		if got := arg(p, "-g"); got != tc.want {
			t.Errorf("%s, %d seconds, %s: got %q, want %q", tc.rate, tc.seconds, tc.output, got, tc.want)
		}
	}
}

func TestIncompleteProfileIsAnError(t *testing.T) {
	in := file(900*mib, video("h264", 1920, 1080))
	spec := load(t, "anime-h265")
	spec.Container = "avi"
	if _, err := Build(in, spec, Options{}); !errors.Is(err, ErrUnsupported) {
		t.Errorf("unknown container: %v", err)
	}
	spec = load(t, "anime-h265")
	spec.Video.X265 = nil
	if _, err := Build(in, spec, Options{}); !errors.Is(err, ErrUnsupported) {
		t.Errorf("no encoder: %v", err)
	}
}
