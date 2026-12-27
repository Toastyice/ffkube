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

func musicSpec(t *testing.T, container v1alpha1.Container) *v1alpha1.TranscodeProfileSpec {
	t.Helper()
	rule := v1alpha1.AudioEncodeSpec{Codec: container.AudioCodec(), Bitrate: "128k"}
	if rule.Codec == "flac" {
		rule.Bitrate = ""
	}
	s := &v1alpha1.TranscodeProfileSpec{Container: container, Audio: v1alpha1.AudioSpec{ConvertLossless: &rule}}
	if err := profile.Prepare(s); err != nil {
		t.Fatal(err)
	}
	return s
}

func sound(codec string) media.Stream { return media.Stream{Type: "audio", Codec: codec, Channels: 2} }

func cover(codec, kind string) media.Stream {
	return media.Stream{Type: "video", Codec: codec, Width: 300, Height: 300, Disposition: map[string]int{"attached_pic": 1}, Tags: map[string]string{"comment": kind}}
}

func music(path, container string, streams ...media.Stream) *media.Info {
	info := file(mib, streams...)
	info.Path, info.Container = path, container
	return info
}

func TestAudioFiles(t *testing.T) {
	twoLanguages := []media.Stream{track("audio", "flac", "eng"), track("audio", "flac", "deu")}
	for _, tc := range []struct {
		name      string
		container v1alpha1.Container
		info      *media.Info
		want      string // outputs, a reason to move, or an error
	}{
		{"flac to opus", "opus", music("a.flac", "flac", sound("flac")), "0:libopus"},
		{"flac to m4a", "m4a", music("a.flac", "flac", sound("flac")), "0:aac"},
		{"flac to mp3", "mp3", music("a.flac", "flac", sound("flac")), "0:libmp3lame"},
		{"wav to flac", "flac", music("a.wav", "", sound("pcm_s16le")), "0:flac"},
		{"cover first", "mp3", music("a.flac", "flac", cover("mjpeg", ""), sound("flac")), "1:libmp3lame 0:copy"},
		{"all covers", "m4a", music("a.flac", "flac", sound("flac"), cover("mjpeg", ""), cover("png", "")), "0:aac 1:copy 2:copy"},
		{"already opus", "opus", music("a.opus", "opus", sound("opus")), "already Opus, and the profile changes nothing"},
		{"already opus with another name", "opus", music("a.ogg", "opus", sound("opus")), "0:copy"},
		{"flac with a wrong name", "flac", music("a.mp3", "flac", sound("flac")), "0:copy"},
		{"already m4a", "m4a", music("a.M4A", "m4a", sound("aac")), "already M4A, and the profile changes nothing"},
		{"an audiobook stays one", "m4a", music("a.m4b", "m4a", sound("aac")), "already M4A, and the profile changes nothing"},
		{"alac in m4a", "m4a", music("a.m4a", "m4a", sound("alac")), "0:aac"},
		{"aac without a container", "m4a", music("a.aac", "", sound("aac")), "0:copy"},
		{"mp3 in opus", "opus", music("a.mp3", "mp3", sound("mp3")), "Opus cannot store #0 audio mp3 und 2ch; set audio.convertLossy"},
		{"wav in an empty profile", "flac", music("a.wav", "", sound("wavpack")), "0:flac"},
		{"a video", "opus", music("a.mkv", "mkv", video("h264", 640, 480), sound("flac")), "the file has a video (#0 video h264 640x480), and Opus stores only audio"},
		{"no audio", "opus", music("a.flac", "flac", cover("png", "")), "the file has no audio"},
		{"two tracks", "opus", music("a.mka", "mkv", twoLanguages...), "the file has 2 audio tracks, and ffkube puts only one into Opus; choose it with audio.keepLanguages"},
	} {
		p, err := Build(tc.info, musicSpec(t, tc.container), Options{})
		got := ""
		switch {
		case err != nil:
			got = strings.TrimPrefix(err.Error(), ErrUnsupported.Error()+": ")
			if !errors.Is(err, ErrUnsupported) {
				t.Errorf("%s: %v may be tried again", tc.name, err)
			}
		case p.Move:
			got = p.Reason
		default:
			got = summary(p)
		}
		if got != tc.want {
			t.Errorf("%s: got %q, want %q", tc.name, got, tc.want)
		}
	}

	surround := sound("flac")
	surround.Channels, surround.ChannelLayout = 6, "5.1"
	if p, err := Build(music("a.flac", "flac", surround), musicSpec(t, "mp3"), Options{}); err != nil || p.Audio().Channels != 2 || !strings.Contains(arg(p, "-filter:0"), "out_chlayout=stereo") {
		t.Errorf("%+v, %v", p, err)
	}

	spec := musicSpec(t, "opus")
	spec.Audio.KeepLanguages = []string{"ger"}
	if p, err := Build(music("a.mka", "mkv", twoLanguages...), spec, Options{}); err != nil || summary(p) != "1:libopus" || len(p.Dropped) != 1 {
		t.Errorf("%+v, %v", p, err)
	}
	spec.Skip = []v1alpha1.SkipRule{{AudioCodecs: []string{"mp3"}}}
	if p, err := Build(music("a.mp3", "mp3", sound("mp3")), spec, Options{}); err != nil || !p.Move || p.Reason != "skip rule 1 matches: all audio in a listed codec" {
		t.Errorf("%+v, %v", p, err)
	}
	// A profile for videos says what to use instead.
	if _, err := Build(music("a.mp3", "mp3", sound("mp3")), load(t, "anime-h265"), Options{}); err == nil || !strings.Contains(err.Error(), "for files with only audio, use container opus") {
		t.Error(err)
	}
}

func TestCoversThatCannotBeKept(t *testing.T) {
	broken := cover("png", "")
	broken.Width = 0
	info := music("a.flac", "flac", sound("flac"), cover("gif", ""), broken, cover("mjpeg", "Cover (back)"), cover("png", "Cover (front)"))
	for container, want := range map[v1alpha1.Container]struct {
		outputs  string
		warnings int
	}{"opus": {"0:libopus 3:copy", 3}, "mp3": {"0:libmp3lame 3:copy 4:copy", 2}} {
		p, err := Build(info, musicSpec(t, container), Options{})
		if err != nil || summary(p) != want.outputs || len(p.Warning) != want.warnings || len(p.Dropped) != want.warnings {
			t.Errorf("%s: %+v, %v", container, p, err)
		}
	}
}

func TestTagsOfAudioFiles(t *testing.T) {
	info := music("a.flac", "flac", sound("flac"))
	info.Tags = map[string]string{"ARTIST": "a", "encoder": "x", "iTunSMPB": "0", "replaygain_track_gain": "-6 dB", "MOOD": "happy"}
	spec := musicSpec(t, "mp3")
	p, err := Build(info, spec, Options{})
	if err != nil {
		t.Fatal(err)
	}
	args := strings.Join(p.Args("in", "out"), " ")
	if !strings.Contains(args, "-metadata iTunSMPB= ") || strings.Contains(args, "replaygain") || strings.Contains(args, "encoder=") {
		t.Error(args)
	}
	if lost := p.LostTags(&media.Info{Tags: map[string]string{"artist": "a", "REPLAYGAIN_TRACK_GAIN": "-6 dB"}}); !slices.Equal(lost, []string{"MOOD"}) {
		t.Errorf("lost %v", lost)
	}

	// After a change of the volume, the notes about it are wrong.
	info.Streams[0].Loudness = map[string]media.Loudness{"": {Average: -10, Peak: -1}}
	spec.Audio.Loudness = &v1alpha1.AudioLoudnessSpec{Target: -16}
	p, err = Build(info, spec, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if args := strings.Join(p.Args("in", "out"), " "); !strings.Contains(args, "-metadata replaygain_track_gain= ") || !strings.Contains(args, "volume=-6.0dB") {
		t.Error(args)
	}
	if lost := p.LostTags(&media.Info{Tags: map[string]string{"artist": "a", "mood": "happy"}}); len(lost) > 0 {
		t.Errorf("lost %v", lost)
	}
}
