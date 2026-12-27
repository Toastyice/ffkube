package convert

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/Toastyice/ffkube/internal/media"
	"github.com/Toastyice/ffkube/internal/plan"
)

// After this check the original goes to the trash, so every rule must be able to fail.
// Duration, channels, missing frames and colours have tests with real files.
func TestCheckOutput(t *testing.T) {
	t.Parallel()
	const video, audio, subtitle, font = 0, 1, 2, 3
	type file struct {
		plan    plan.Plan
		streams []media.Stream
		tracks  media.Tracks
	}
	for _, tc := range []struct {
		name   string
		change func(*file)
		want   string // empty means that the difference is fine
	}{
		{"same", func(*file) {}, ""},
		{"stream missing", func(f *file) { f.streams = f.streams[:font] }, "expected 4 streams, found 3"},
		{"one more sound", func(f *file) { f.streams = append(f.streams, media.Stream{Index: 4, Type: "audio"}) }, "expected 4 streams, found 5"},
		{"chapter names of MP4", func(f *file) { f.streams = append(f.streams, media.Stream{Index: 4, Type: "data"}) }, ""},
		{"type", func(f *file) { f.streams[audio].Type = "video" }, "became video aac"},
		{"codec", func(f *file) { f.streams[video].Codec = "h264" }, "became video h264, expected hevc"},
		{"codec of a font", func(f *file) { f.streams[font].Codec = "otf" }, "became attachment otf, expected ttf"},
		{"language", func(f *file) { f.streams[audio].Tags = nil }, "lost its language, now und"},
		{"language of a subtitle", func(f *file) { f.streams[subtitle].Tags = nil }, "lost its language, now und"},
		{"copied subtitle is shorter", func(f *file) { f.tracks[subtitle] = media.Track{Packets: 4} }, "has 4 entries, expected 5"},
		{"converted subtitle is shorter", func(f *file) {
			f.plan.Outputs[subtitle].Encoder = "ass"
			f.tracks[subtitle] = media.Track{Packets: 4}
		}, ""},
		// The duration alone does not show this for a very short track.
		{"empty", func(f *file) { f.tracks[audio] = media.Track{} }, "is empty"},
		{"width", func(f *file) { f.streams[video].Width = 1278 }, "1278 wide, expected 1280"},
		{"height of an unchanged video", func(f *file) {
			f.plan.Unchanged = true
			f.streams[video].Height = 718
		}, "718 high, expected 720"},
		{"height was rounded", func(f *file) { f.streams[video].Height = 718 }, ""},
		{"interlaced", func(f *file) { f.streams[video].FieldOrder = "tt" }, "interlaced (tt)"},
		{"interlaced as planned", func(f *file) {
			f.plan.Progressive = false
			f.streams[video].FieldOrder = "tt"
		}, ""},
		{"pixel format", func(f *file) { f.streams[video].PixelFormat = "yuv420p10le" }, "pixel format is yuv420p10le, expected yuv420p"},
		{"full colour range", func(f *file) { f.streams[video].PixelFormat = "yuvj420p" }, ""},
		{"pixel format not planned", func(f *file) {
			f.plan.PixelFormat = ""
			f.streams[video].PixelFormat = "yuv420p10le"
		}, ""},
	} {
		german := map[string]string{"language": "ger"}
		streams := func() []media.Stream {
			return []media.Stream{
				{Index: video, Type: "video", Codec: "hevc", Width: 1280, Height: 720, PixelFormat: "yuv420p", FieldOrder: "progressive"},
				{Index: audio, Type: "audio", Codec: "aac", Tags: german},
				{Index: subtitle, Type: "subtitle", Codec: "subrip", Tags: german},
				{Index: font, Type: "attachment", Codec: "ttf"},
			}
		}
		tracks := func() media.Tracks {
			return media.Tracks{
				video:    {Packets: 250, End: 10 * time.Second},
				audio:    {Packets: 5, End: 100 * time.Millisecond},
				subtitle: {Packets: 5, End: 9 * time.Second},
			}
		}
		f := file{
			plan:    plan.Plan{Width: 1280, Height: 720, Progressive: true, PixelFormat: "yuv420p"},
			streams: streams(),
			tracks:  tracks(),
		}
		for _, s := range streams() {
			f.plan.Outputs = append(f.plan.Outputs, plan.Output{Source: s, Encoder: "copy", Codec: s.Codec, Language: s.Language()})
		}
		tc.change(&f)
		err := checkOutput(&f.plan, tracks(), &media.Info{Streams: f.streams}, f.tracks, time.Second)
		switch {
		case tc.want == "" && err != nil:
			t.Errorf("%s: %v", tc.name, err)
		case tc.want != "" && (!errors.Is(err, ErrVerify) || !strings.Contains(err.Error(), tc.want)):
			t.Errorf("%s: got %v, want %q", tc.name, err, tc.want)
		}
	}
}

// Not every HDR10 file names its colour range, but every encoder writes one.
func TestHDRRange(t *testing.T) {
	for _, c := range []struct {
		source, result string
		ok             bool
	}{
		{"tv", "tv", true},
		{"", "tv", true},
		{"unknown", "tv", true},
		{"tv", "", true},
		{"", "pc", false},
		{"tv", "pc", false},
		{"pc", "tv", false},
		{"pc", "", false},
	} {
		video := func(colours string) media.Stream {
			return media.Stream{Type: "video", Transfer: "smpte2084", Primaries: "bt2020", Matrix: "bt2020nc", Range: colours}
		}
		if err := checkHDR(video(c.source), video(c.result)); (err == nil) != c.ok {
			t.Errorf("range %q became %q: %v", c.source, c.result, err)
		}
	}
}
