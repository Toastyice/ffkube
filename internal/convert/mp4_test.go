package convert

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Toastyice/ffkube/internal/plan"
)

// mp4Env has a clip as its source and a profile that keeps all tracks.
func mp4Env(t *testing.T, name string, ffmpegArgs ...string) *env {
	t.Helper()
	e := newEnv(t, hevcClip, name, "gameplay-h265")
	mp4(&e.req.Profile.Spec)
	e.req.Profile.Spec.Verify.MinSavingPercent = 0
	must(ffmpeg(append(ffmpegArgs, e.src())...))
	return e
}

func probe(t *testing.T, path, entries string) string {
	t.Helper()
	out, err := exec.Command("ffprobe", "-v", "error", "-show_entries", entries, "-of", "compact=p=0:nk=1", path).Output()
	must(err)
	return strings.TrimSpace(string(out))
}

func TestMP4(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	srt, ass, chapters := filepath.Join(dir, "s.srt"), filepath.Join(dir, "s.ass"), filepath.Join(dir, "c.txt")
	must(os.WriteFile(srt, []byte("1\n00:00:00,200 --> 00:00:00,900\nHello\n"), 0o600))
	must(ffmpeg("-i", srt, ass))
	must(os.WriteFile(chapters, []byte(";FFMETADATA1\ntitle=Film\n[CHAPTER]\nTIMEBASE=1/1000\nSTART=0\nEND=1000\ntitle=One\n"+
		"[CHAPTER]\nTIMEBASE=1/1000\nSTART=1000\nEND=2000\ntitle=Two\n"), 0o600))
	e := mp4Env(t, "film.mkv", "-i", hevcClip, "-i", srt, "-i", ass, "-i", chapters,
		"-map", "0:v", "-map", "0:a", "-map", "0:a", "-map", "1", "-map", "2", "-map_metadata", "3", "-map_chapters", "3", "-t", "2",
		"-c:v", "libx264", "-preset", "ultrafast", "-c:a:0", "flac", "-c:a:1", "ac3", "-c:s:0", "srt", "-c:s:1", "ass", "-timecode", "01:00:00:00",
		"-metadata:s:a:0", "language=ja", "-metadata:s:a:1", "language=ger", "-metadata:s:a:1", "title=Commentary", "-metadata:s:s:0", "language=sv",
		"-disposition:s:0", "forced")
	r := e.mustConvert()
	e.published("film.mp4")
	out := e.out(r.Output)
	// The last two are the chapter names and the time code.
	if got := e.streams(out); got != "hevc/320x180/yuv420p aac/jpn ac3/deu mov_text/swe mov_text/und bin_data/eng /eng" {
		t.Error(got)
	}
	if len(r.Warnings) != 1 || !strings.Contains(r.Warnings[0], "loses fonts") {
		t.Errorf("warnings %q", r.Warnings)
	}
	if got := probe(t, out, "chapter_tags=title:format_tags=title"); got != "One\nTwo\nFilm" {
		t.Errorf("chapters and title: %q", got)
	}
	if got := probe(t, out, "stream_tags=name"); !strings.Contains(got, "Commentary") {
		t.Errorf("track titles: %q", got)
	}
	if got := probe(t, out, "stream_disposition=forced"); !strings.Contains(got, "1") {
		t.Errorf("forced subtitles: %q", got)
	}
	if got := probe(t, out, "stream=codec_tag_string"); !strings.HasPrefix(got, "hvc1") {
		t.Errorf("video tag: %q", got)
	}
	data, err := os.ReadFile(out)
	must(err)
	if index, content := bytes.Index(data, []byte("moov")), bytes.Index(data, []byte("mdat")); index < 0 || index > content {
		t.Errorf("the index is at %d, after the content at %d", index, content)
	}
}

// Subtitles and time code come from MP4 and go into MP4 again.
func TestMP4ToMP4(t *testing.T) {
	t.Parallel()
	e := newEnv(t, gameplayClip, "clip.mp4", "gameplay-h265")
	mp4(&e.req.Profile.Spec)
	r := e.mustConvert()
	e.published("clip.mp4")
	if got := e.streams(e.out(r.Output)); !strings.HasPrefix(got, "hevc/1920x1080/yuv420p aac/und aac/und mov_text/und") || len(r.Warnings) != 0 {
		t.Errorf("%s, warnings %q", got, r.Warnings)
	}
}

// Every kind of audio that the plan copies into MP4 must also pass the checks.
func TestMP4Audio(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ encoder, file, want string }{
		{"aac", "a.mkv", "aac"},
		{"aac", "a.ts", "aac"}, // packed differently there
		{"ac3", "a.mkv", "ac3"},
		{"eac3", "a.mkv", "eac3"},
		{"libmp3lame", "a.mkv", "mp3"},
		{"libopus", "a.mkv", "opus"},
		{"flac", "a.mkv", "flac"},
		{"alac", "a.mkv", "alac"},
		{"dca", "a.mkv", "dts"},
		{"mp2", "a.ts", ""}, // would come out labelled as MP3
		{"truehd", "a.mkv", ""},
		{"pcm_s16le", "a.mkv", ""},
	} {
		t.Run(tc.encoder+" "+tc.file, func(t *testing.T) {
			t.Parallel()
			e := mp4Env(t, tc.file, "-i", hevcClip, "-t", "2", "-ar", "48000", "-ac", "2", "-strict", "-2",
				"-c:v", "copy", "-c:a", tc.encoder, "-metadata:s:a:0", "language=eng")
			e.req.Profile.Spec.Audio.ConvertLossless = nil
			if tc.want == "" {
				if _, err := e.convert(); !errors.Is(err, plan.ErrUnsupported) {
					t.Errorf("got %v", err)
				}
				e.untouched()
				return
			}
			r := e.mustConvert()
			e.published("a.mp4")
			if got := e.streams(e.out(r.Output)); got != "hevc/320x180/yuv420p "+tc.want+"/eng" || len(r.Warnings) != 0 {
				t.Errorf("%s, warnings %q", got, r.Warnings)
			}
		})
	}
}
