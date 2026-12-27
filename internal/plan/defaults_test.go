package plan

import (
	"strings"
	"testing"

	"github.com/Toastyice/ffkube/api/v1alpha1"
	"github.com/Toastyice/ffkube/internal/media"
)

func TestDefaultTracks(t *testing.T) {
	// Each track is "language flags title", with the flags d (default), f (forced),
	// h (hearing impaired) and c (comment).
	parse := func(kind, codec, text string) media.Stream {
		p := strings.SplitN(text, " ", 3)
		s := track(kind, codec, p[0])
		s.Disposition = map[string]int{}
		for i, flag := range map[string]string{"d": "default", "f": "forced", "h": "hearing_impaired", "c": "comment"} {
			if len(p) > 1 && strings.Contains(p[1], i) {
				s.Disposition[flag] = 1
			}
		}
		if len(p) > 2 {
			s.Tags["title"] = p[2]
		}
		return s
	}
	for _, tc := range []struct {
		name, want string // + is made the default, - loses the mark or does not have it, . stays as it is
		languages  []string
		tracks     []string
		audio      bool
	}{
		{"audio", "-+", []string{"jpn"}, []string{"eng d", "jpn -"}, true},
		{"other spelling", "-+", []string{"ja"}, []string{"eng d", "ja -"}, true},
		{"already right", "+-", []string{"jpn"}, []string{"jpn d", "eng -"}, true},
		{"second language", "-+", []string{"jpn", "ger"}, []string{"eng d", "ger -"}, true},
		{"order of the profile counts", "-+", []string{"jpn", "ger"}, []string{"ger d", "jpn -"}, true},
		{"none of them", "..", []string{"jpn"}, []string{"eng d", "ger -"}, true},
		{"not set", "..", nil, []string{"eng d", "ger -"}, true},
		{"the first of two", "-+-", []string{"jpn"}, []string{"eng d", "jpn -", "jpn -"}, true},
		{"the marked one of two", "--+", []string{"jpn"}, []string{"eng d", "jpn -", "jpn d"}, true},
		{"commentary by flag", "-+", []string{"eng"}, []string{"eng dc", "eng -"}, true},
		{"commentary by title", "-+", []string{"eng"}, []string{"eng d Audio Commentary", "eng - Surround"}, true},
		{"only commentary", "-+", []string{"eng", "jpn"}, []string{"eng c", "jpn -"}, true},
		{"untagged", "+", []string{"und"}, []string{"und -"}, true},

		{"subtitles", "-+", []string{"ger"}, []string{"eng d", "ger -"}, false},
		{"forced", "-+", []string{"ger"}, []string{"ger df", "ger -"}, false},
		{"only forced", "-+", []string{"ger", "eng"}, []string{"ger f", "eng -"}, false},
		{"forced by title", "-+", []string{"ger"}, []string{"ger d German (Forced)", "ger -"}, false},
		{"signs", "-+", []string{"eng"}, []string{"eng d Signs & Songs", "eng - Dialogue"}, false},
		{"full, with signs", "+", []string{"eng"}, []string{"eng - Full Subtitles + Signs"}, false},
		{"hard of hearing", "-+", []string{"eng"}, []string{"eng dh", "eng -"}, false},
		{"hard of hearing by title", "-+", []string{"eng"}, []string{"eng d English SDH", "eng -"}, false},
		{"only hard of hearing", "+-", []string{"eng", "ger"}, []string{"eng h", "ger -"}, false},
	} {
		spec := load(t, "anime-h265")
		spec.Audio, spec.Subtitles = v1alpha1.AudioSpec{}, v1alpha1.SubtitleSpec{}
		kind, codec := "subtitle", "subrip"
		if tc.audio {
			kind, codec = "audio", "aac"
			spec.Audio.DefaultLanguages = tc.languages
		} else {
			spec.Subtitles.DefaultLanguages = tc.languages
		}
		streams := []media.Stream{video("h264", 1920, 1080)}
		for _, s := range tc.tracks {
			streams = append(streams, parse(kind, codec, s))
		}
		p, err := Build(file(900*mib, streams...), spec, Options{})
		if err != nil {
			t.Fatal(err)
		}
		got := ""
		for _, o := range p.Outputs[1:] {
			switch {
			case o.Default == nil:
				got += "."
			case *o.Default:
				got += "+"
			default:
				got += "-"
			}
		}
		if got != tc.want {
			t.Errorf("%s: got %s, want %s", tc.name, got, tc.want)
		}
		if args := strings.Join(p.Args("in", "out"), " "); strings.Contains(args, "-disposition:1 +default") != (tc.want[0] == '+') {
			t.Errorf("%s: %s", tc.name, args)
		}
	}

	// The surround track is the default, not the stereo version of it.
	spec := load(t, "anime-h265")
	spec.Audio = v1alpha1.AudioSpec{DefaultLanguages: []string{"jpn"}, AddStereo: &v1alpha1.AudioStereoSpec{Codec: "aac", Bitrate: "160k"}}
	surround := track("audio", "ac3", "jpn")
	surround.Channels = 6
	p, err := Build(file(900*mib, video("h264", 1920, 1080), surround), spec, Options{})
	if err != nil || arg(p, "-disposition:1") != "+default" || arg(p, "-disposition:2") != "-default" {
		t.Errorf("%v, %v", p.Args("in", "out"), err)
	}
}
