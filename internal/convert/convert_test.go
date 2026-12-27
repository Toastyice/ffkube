package convert

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/Toastyice/ffkube/api/v1alpha1"
	"github.com/Toastyice/ffkube/internal/media"
	"github.com/Toastyice/ffkube/internal/plan"
	"github.com/Toastyice/ffkube/internal/profile"
)

// Clips shared by all tests, 6 seconds each.
var animeClip, gameplayClip, hevcClip string

func TestMain(m *testing.M) {
	if os.Getenv(blockEnv) != "" {
		blockedMain()
	}
	os.Exit(setup(m))
}

func setup(m *testing.M) int {
	dir, err := os.MkdirTemp("", "clips-")
	if err != nil {
		panic(err)
	}
	defer os.RemoveAll(dir)
	srt := filepath.Join(dir, "s.srt")
	font := filepath.Join(dir, "f.ttf")
	must(os.WriteFile(srt, []byte("1\n00:00:00,000 --> 00:00:01,000\nhi\n\n2\n00:00:02,000 --> 00:00:03,000\nyou\n"), 0o600))
	must(os.WriteFile(font, []byte("not a font"), 0o600))
	animeClip = filepath.Join(dir, "anime.mkv")
	gameplayClip = filepath.Join(dir, "gameplay.mp4")
	hevcClip = filepath.Join(dir, "hevc.mkv")
	const sound, tone = "sine=d=6", "sine=440:d=6"
	must(ffmpeg("-f", "lavfi", "-i", "testsrc2=s=320x180:r=24:d=6", "-f", "lavfi", "-i", sound, "-f", "lavfi", "-i", tone, "-i", srt, "-i", srt,
		"-map", "0", "-map", "1", "-map", "2", "-map", "3", "-map", "4", "-c:v", "libx264", "-preset", "ultrafast",
		"-c:a:0", "flac", "-c:a:1", "ac3", "-c:s", "srt",
		"-metadata:s:a:0", "language=jpn", "-metadata:s:a:1", "language=eng",
		"-metadata:s:s:0", "language=eng", "-metadata:s:s:1", "language=ger",
		"-attach", font, "-metadata:s:t", "mimetype=application/x-truetype-font", animeClip))
	must(ffmpeg("-f", "lavfi", "-i", "testsrc2=s=2560x1440:r=30:d=6", "-f", "lavfi", "-i", sound, "-f", "lavfi", "-i", tone, "-i", srt,
		"-map", "0", "-map", "1", "-map", "2", "-map", "3", "-vf", "select='not(eq(mod(n,7),3))'", "-fps_mode", "vfr",
		"-c:v", "libx264", "-preset", "ultrafast", "-c:a:0", "aac", "-c:a:1", "aac", "-c:s", "mov_text", "-timecode", "00:00:00:00", gameplayClip))
	must(ffmpeg("-f", "lavfi", "-i", "testsrc2=s=320x180:r=24:d=6", "-f", "lavfi", "-i", sound,
		"-c:v", "libx265", "-preset", "ultrafast", "-crf", "45", "-x265-params", "log-level=error", "-c:a", "aac", "-metadata:s:a:0", "language=jpn", hevcClip))
	return m.Run()
}

func must(err error) {
	if err != nil {
		panic(err)
	}
}

func ffmpeg(args ...string) error {
	out, err := exec.Command("ffmpeg", append([]string{"-v", "error", "-y"}, args...)...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("%w: %s", err, out)
	}
	return nil
}

type env struct {
	*testing.T
	conv *Converter
	req  Request
}

// newEnv puts a copy of clip at input/source. The real profile is used, with
// a fast preset.
func newEnv(t *testing.T, clip, source, prof string) *env {
	t.Helper()
	root := t.TempDir()
	p, err := profile.Load("../../profiles/" + prof + ".yaml")
	if err != nil {
		t.Fatal(err)
	}
	p.Spec.Skip = nil
	p.Spec.Video.X265.Preset = "ultrafast"
	p.Spec.Verify.MaxDurationDrift = &metav1.Duration{Duration: time.Second}
	e := &env{T: t,
		conv: &Converter{FFmpeg: "ffmpeg", FFprobe: "ffprobe", Threads: 2, Log: slog.New(slog.NewTextHandler(t.Output(), nil))},
		req: Request{Profile: p, Source: source, Scratch: t.TempDir(), Folders: Folders{
			Input: filepath.Join(root, "in"), Output: filepath.Join(root, "out"),
			Staging: filepath.Join(root, ".staging"), Trash: filepath.Join(root, ".trash"),
		}},
	}
	data, err := os.ReadFile(clip)
	if err != nil {
		t.Fatal(err)
	}
	e.write(e.src(), data)
	return e
}

func (e *env) src() string { return filepath.Join(e.req.Folders.Input, e.req.Source) }
func (e *env) out(name string) string {
	return filepath.Join(e.req.Folders.Output, name)
}

func (e *env) write(path string, data []byte) {
	e.Helper()
	if err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o755), os.WriteFile(path, data, 0o644)); err != nil {
		e.Fatal(err)
	}
}

func (e *env) convert() (*Result, error) { return e.conv.Convert(context.Background(), e.req) }

// mustConvert also checks for every clip that the preview told the truth.
func (e *env) mustConvert() *Result {
	e.Helper()
	p, err := e.conv.Preview(e.Context(), e.req)
	if err != nil {
		e.Fatal(err)
	}
	r, err := e.convert()
	if err != nil {
		e.Fatal(err)
	}
	if r.Action == "resumed" || r.VideoKept { // known only after trying
		return r
	}
	action := map[string]string{"converted": PreviewConvert, "moved": PreviewMove}[r.Action]
	if p.Action != action || p.Output != r.Output || p.SourceVideo != r.SourceVideo || p.OutputVideo != r.OutputVideo || !slices.Equal(p.Dropped, r.Dropped) {
		e.Errorf("the preview was wrong:\n%+v\n%+v", p, r)
	}
	return r
}

func files(t *testing.T, dir string) []string {
	var out []string
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			rel, _ := filepath.Rel(dir, p)
			out = append(out, rel)
		}
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// untouched asserts that a failed run left the original and nothing else.
func (e *env) untouched() {
	e.Helper()
	if _, err := os.Stat(e.src()); err != nil {
		e.Errorf("the original is gone: %v", err)
	}
	for _, d := range []string{e.req.Folders.Output, e.req.Folders.Trash, e.req.Folders.Staging, e.req.Scratch} {
		if f := files(e.T, d); len(f) > 0 {
			e.Errorf("leftovers in %s: %v", filepath.Base(d), f)
		}
	}
}

// published asserts the final state of a successful run.
func (e *env) published(name string) {
	e.Helper()
	if f := files(e.T, e.req.Folders.Output); !slices.Equal(f, []string{name}) {
		e.Errorf("output folder has %v, want %s", f, name)
	}
	if f := files(e.T, e.req.Folders.Trash); len(f) != 1 || !strings.HasSuffix(f[0], filepath.Base(e.req.Source)) {
		e.Errorf("trash has %v", f)
	}
	if f := files(e.T, e.req.Folders.Input); len(f) > 0 {
		e.Errorf("leftovers: %v", f)
	}
	// Only the small record of the success stays.
	if f := files(e.T, e.req.Folders.Staging); len(f) != 1 || filepath.Base(f[0]) != "state.json" {
		e.Errorf("staging has %v", f)
	}
}

func (e *env) streams(path string) string {
	e.Helper()
	info, err := e.conv.prober().Probe(context.Background(), path)
	if err != nil {
		e.Fatal(err)
	}
	var out []string
	for _, s := range info.Streams {
		d := s.Codec
		if s.Type == "video" {
			d += fmt.Sprintf("/%dx%d/%s", s.Width, s.Height, s.PixelFormat)
		} else if s.Type != "attachment" {
			d += "/" + s.Language()
		}
		out = append(out, d)
	}
	return strings.Join(out, " ")
}

// fakeFFmpeg replaces ffmpeg with a script, except for looking at the source.
func (e *env) fakeFFmpeg(script string) {
	path := filepath.Join(e.TempDir(), "ffmpeg")
	if err := os.WriteFile(path, []byte("#!/bin/bash\ncase \"$*\" in *idet*) exec ffmpeg \"$@\";; esac\n"+script+"\n"), 0o755); err != nil {
		e.Fatal(err)
	}
	e.conv.FFmpeg = path
}

func TestAnime(t *testing.T) {
	t.Parallel()
	e := newEnv(t, animeClip, "Show [Group]/S01/Épisode 'one' 100%.mkv", "anime-h265")
	fi, err := os.Stat(e.src())
	must(err)
	e.req.ExpectBytes, e.req.ExpectMtime = fi.Size(), fi.ModTime().Unix()
	r := e.mustConvert()
	e.published("Show [Group]/S01/Épisode 'one' 100%.mkv")
	if got := e.streams(e.out(r.Output)); got != "hevc/320x180/yuv420p10le aac/jpn subrip/eng ttf" {
		t.Error(got)
	}
	if len(r.Dropped) != 2 || r.Action != "converted" || len(r.Warnings) != 0 {
		t.Errorf("%+v", r)
	}
}

// A subtitle track that ends early must not hold the progress back.
// out_time and speed stop at the last subtitle, so they must not be used.
func TestProgressWithShortSubtitles(t *testing.T) {
	const script = `for f in 0 36 72 144; do echo "frame=$f"; echo fps=12.0; echo out_time_us=1000; echo speed=0.01x; echo progress=continue; done`
	var got []Progress
	c := &Converter{FFmpeg: "sh", Log: slog.New(slog.DiscardHandler), Progress: func(p Progress) { got = append(got, p) }}
	if _, err := c.runFFmpeg(t.Context(), StageEncoding, []string{"-c", script}, media.Track{Packets: 144, End: 6 * time.Second}, math.MaxInt64); err != nil {
		t.Fatal(err)
	}
	want := []Progress{
		{Stage: StageEncoding, Percent: 0, FPS: 12, Speed: 0.5, RemainingSeconds: 12},
		{Stage: StageEncoding, Percent: 25, FPS: 12, Speed: 0.5, RemainingSeconds: 9},
		{Stage: StageEncoding, Percent: 50, FPS: 12, Speed: 0.5, RemainingSeconds: 6},
		{Stage: StageEncoding, Percent: 100, FPS: 12, Speed: 0.5},
	}
	if !slices.Equal(got, want) {
		t.Errorf("got %+v, want %+v", got, want)
	}
}

func TestMessages(t *testing.T) {
	const again = "    Last message repeated 1 times"
	tests := []struct {
		name        string
		lines, want []string
	}{
		{"harmless and repeated", []string{"[in#0 @ 0x55d0c8] UDTA parsing failed retrying raw", again}, nil},
		{"real and repeated", []string{"[h264 @ 0x1a] error while decoding", again, "[h264 @ 0x2b] error while decoding"},
			[]string{"ffmpeg: [h264] error while decoding"}},
		{"real after harmless", []string{"UDTA parsing failed retrying raw", again, "bad", again}, []string{"ffmpeg: bad"}},
		{"too many", []string{"1", "2", "3", "4", "5", "6", "7"},
			[]string{"ffmpeg: 1", "ffmpeg: 2", "ffmpeg: 3", "ffmpeg: 4", "ffmpeg: 5", "ffmpeg printed more messages, see the log"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var log strings.Builder
			c := &Converter{FFmpeg: "sh", Log: slog.New(slog.NewTextHandler(&log, &slog.HandlerOptions{Level: slog.LevelWarn}))}
			args := append([]string{"-c", `printf '%s\n' "$@" >&2`, "sh"}, tt.lines...)
			got, err := c.runFFmpeg(t.Context(), StageEncoding, args, media.Track{}, math.MaxInt64)
			if err != nil || !slices.Equal(got, tt.want) {
				t.Errorf("got %q, %v, want %q", got, err, tt.want)
			}
			if len(tt.want) == 0 && log.Len() > 0 {
				t.Errorf("harmless messages were logged: %s", &log)
			}
		})
	}
}

func TestGameplay(t *testing.T) {
	t.Parallel()
	e := newEnv(t, gameplayClip, "clip.mp4", "gameplay-h265")
	var stages []string
	e.conv.Progress = func(p Progress) {
		if !slices.Contains(stages, p.Stage) {
			stages = append(stages, p.Stage)
		}
	}
	r := e.mustConvert()
	e.published("clip.mkv")
	if want := []string{StageChecking, StageEncoding, StageVerifying, StagePublishing}; !slices.Equal(stages, want) {
		t.Errorf("stages %q, want %q", stages, want)
	}
	if r.VMAF != nil {
		t.Error("VMAF must be off by default")
	}
	if r.SourceVideo != "h264 2560x1440" || r.OutputVideo != "hevc 1920x1080" || r.Frames < 100 || r.AverageFPS <= 0 || r.Seconds <= 0 {
		t.Errorf("%+v", r)
	}
	if len(r.Warnings) != 0 {
		t.Errorf("%q", r.Warnings)
	}
	if got := e.streams(e.out(r.Output)); got != "hevc/1920x1080/yuv420p aac/und aac/und subrip/und" {
		t.Error(got)
	}
}

func TestSmallHEVCIsMovedUnchanged(t *testing.T) {
	t.Parallel()
	e := newEnv(t, hevcClip, "a/ep.mkv", "anime-h265")
	p, err := profile.Load("../../profiles/anime-h265.yaml")
	if err != nil {
		t.Fatal(err)
	}
	e.req.Profile = p
	e.conv.FFmpeg = "/nonexistent" // must not even look at the pictures
	before, _ := os.ReadFile(e.src())
	if r := e.mustConvert(); r.Action != "moved" || r.OutputVideo != "hevc 320x180" || r.Frames != 0 {
		t.Errorf("%+v", r)
	}
	after, _ := os.ReadFile(e.out("a/ep.mkv"))
	if string(before) != string(after) || len(files(t, e.req.Folders.Trash)) != 0 {
		t.Error("the file was not simply moved")
	}
}

func TestInterruptedMoveIsResumed(t *testing.T) {
	t.Parallel()
	for _, moved := range []bool{false, true} {
		e := newEnv(t, hevcClip, "ep.mkv", "anime-h265")
		must(e.req.Folders.check("ep.mkv"))
		j, err := openJob(e.req.Folders, "ep.mkv", "")
		must(err)
		fi, _ := os.Stat(e.src())
		must(os.MkdirAll(j.dir, 0o755))
		must(j.save(&state{Source: "ep.mkv", Output: "ep.mkv", Move: true, SourceBytes: fi.Size(), SourceModTime: fi.ModTime()}))
		if moved {
			must(publish(e.src(), e.out("ep.mkv")))
		}
		j.close()
		if r := e.mustConvert(); r.Action != "resumed" {
			t.Error(r.Action)
		}
		if _, err := os.Stat(e.out("ep.mkv")); err != nil {
			t.Error(err)
		}
		if r := e.mustConvert(); r.Action != "resumed" { // it is remembered
			t.Error(r.Action)
		}
	}
}

func TestOriginalVideoIsKeptWhenReencodingSavesNothing(t *testing.T) {
	t.Parallel()
	e := newEnv(t, hevcClip, "ep.mkv", "anime-h265")
	e.req.Profile.Spec.Video.X265.CRF = []v1alpha1.CRFRule{{Value: 5}}
	e.req.Profile.Spec.Verify.VMAF = &v1alpha1.VMAFSpec{EveryNthFrame: 5}
	r := e.mustConvert()
	e.published("ep.mkv")
	if !r.VideoKept || r.VMAF != nil { // a copy needs no score
		t.Errorf("%+v", r)
	}
	if got := e.streams(e.out("ep.mkv")); got != "hevc/320x180/yuv420p aac/jpn" {
		t.Error(got)
	}
}

func TestEmptyFoldersAreRemoved(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		clip, other string
		keep        bool
		want        []string // what is left in the input folder
	}{
		"converted":         {clip: animeClip, want: nil},
		"moved":             {clip: hevcClip, want: nil},
		"original kept":     {clip: animeClip, keep: true, want: []string{"Show", "Show/S01", "Show/S01/ep1.mkv"}},
		"another season":    {clip: hevcClip, other: "Show/S02/ep1.mkv", want: []string{"Show", "Show/S02", "Show/S02/ep1.mkv"}},
		"a file next to it": {clip: hevcClip, other: "Show/S01/ep1.srt", want: []string{"Show", "Show/S01", "Show/S01/ep1.srt"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t, tc.clip, "Show/S01/ep1.mkv", "anime-h265")
			if tc.clip == hevcClip {
				p, err := profile.Load("../../profiles/anime-h265.yaml")
				must(err)
				e.req.Profile = p // small HEVC files are only moved
			}
			e.req.KeepOriginal = tc.keep
			if tc.other != "" {
				e.write(filepath.Join(e.req.Folders.Input, tc.other), []byte("x"))
			}
			e.mustConvert()
			var left []string
			must(filepath.WalkDir(e.req.Folders.Input, func(p string, _ fs.DirEntry, err error) error {
				if rel, _ := filepath.Rel(e.req.Folders.Input, p); rel != "." {
					left = append(left, rel)
				}
				return err // also if the input folder itself is gone
			}))
			if !slices.Equal(left, tc.want) {
				t.Errorf("left %q, want %q", left, tc.want)
			}
		})
	}
}

func TestKeepOriginal(t *testing.T) {
	t.Parallel()
	e := newEnv(t, animeClip, "ep.mkv", "anime-h265")
	e.req.KeepOriginal = true
	e.mustConvert()
	if _, err := os.Stat(e.src()); err != nil || len(files(t, e.req.Folders.Trash)) != 0 {
		t.Error("the original was moved")
	}
	if _, err := e.convert(); !errors.Is(err, ErrExists) {
		t.Errorf("second run: %v", err)
	}
}

// Two requests for one file, such as with two profiles, know nothing of each other.
func TestRequestsWithID(t *testing.T) {
	t.Parallel()
	e := newEnv(t, animeClip, "ep.mkv", "anime-h265")
	e.req.KeepOriginal, e.req.ID, e.req.Folders.Trash = true, "first", ""
	original, err := os.ReadFile(e.src())
	must(err)

	// The first one was stopped before it could publish.
	must(e.req.Folders.check(e.req.Source))
	j, err := openJob(e.req.Folders, e.req.Source, "first")
	must(err)
	fi, err := os.Stat(e.src())
	must(err)
	tmp := filepath.Join(e.req.Scratch, "x")
	e.write(tmp, []byte("result of the first"))
	must(j.stage(t.Context(), tmp, &state{Source: "ep.mkv", SourceBytes: fi.Size(), SourceModTime: fi.ModTime(),
		Output: "ep.mkv", KeepOriginal: true}, 0o644))
	j.close()

	second := e.req
	second.ID, second.Folders.Output = "second", filepath.Join(e.TempDir(), "other")
	r, err := e.conv.Convert(t.Context(), second)
	if err != nil || r.Action != "converted" {
		t.Fatalf("the second request: %+v, %v", r, err)
	}
	if got, _ := os.ReadFile(filepath.Join(second.Folders.Output, "ep.mkv")); len(got) == 0 || string(got) == "result of the first" {
		t.Error("the second request published the result of the first")
	}

	for range 2 { // the first retry publishes, the next one finds nothing to do
		if r := e.mustConvert(); r.Action != "resumed" {
			t.Error(r.Action)
		}
	}
	if got, _ := os.ReadFile(e.out("ep.mkv")); string(got) != "result of the first" {
		t.Error("the first request published something else")
	}
	if got, _ := os.ReadFile(e.src()); !bytes.Equal(got, original) {
		t.Error("the original was changed")
	}
}

func TestTrashIsOnlyOptionalIfTheOriginalStays(t *testing.T) {
	t.Parallel()
	e := newEnv(t, animeClip, "ep.mkv", "anime-h265")
	e.req.Folders.Trash = ""
	if _, err := e.convert(); err == nil {
		t.Error("accepted")
	}
	if _, err := os.Stat(e.src()); err != nil || len(files(t, e.req.Folders.Output)) != 0 {
		t.Errorf("something was moved: %v", err)
	}
}

// The failures below must all leave the original alone.
func TestFailures(t *testing.T) {
	t.Parallel()
	cut := func(e *env) {
		data, _ := os.ReadFile(e.src())
		e.write(e.src(), data[:len(data)*6/10])
	}
	// The number is how H.264 itself names the brightness curve.
	markTransfer := func(curve int) func(e *env) {
		return func(e *env) {
			must(ffmpeg("-i", animeClip, "-map", "0", "-c", "copy", "-bsf:v", fmt.Sprintf("h264_metadata=transfer_characteristics=%d", curve), e.src()))
		}
	}
	for _, tc := range []struct {
		name      string
		prepare   func(e *env)
		want      error
		permanent bool
	}{
		{"source cut off", cut, ErrBadInput, true},
		{"cut-off file is not skipped either", func(e *env) {
			p, _ := profile.Load("../../profiles/anime-h265.yaml")
			p.Spec.Skip[0].Codecs = []string{"h264"}
			e.req.Profile = p
			cut(e)
		}, ErrBadInput, true},
		{"not a video", func(e *env) { e.write(e.src(), []byte("hello")) }, media.ErrUnreadable, true},
		{"empty file", func(e *env) { e.write(e.src(), nil) }, ErrBadInput, true},
		{"disk full", func(e *env) { e.fakeFFmpeg(`trap '' XFSZ; ulimit -f 60; exec ffmpeg "$@"`) }, nil, false},
		{"ffmpeg crashes", func(e *env) { e.fakeFFmpeg(`echo progress=end; kill -KILL $$`) }, nil, false},
		{"ffmpeg is missing", func(e *env) { e.conv.FFmpeg = "/nonexistent" }, nil, false},
		{"output too short but exit code 0", func(e *env) {
			e.fakeFFmpeg(`exec ffmpeg "${@:1:$#-1}" -t 3 "${@: -1}"`)
		}, ErrVerify, true},
		{"frames missing in the middle but exit code 0", func(e *env) {
			e.fakeFFmpeg(`exec ffmpeg "${@:1:$#-1}" -vf "select='not(between(t,2,4))'" "${@: -1}"`)
		}, ErrVerify, true},
		{"HDR10", markTransfer(16), plan.ErrUnsupported, true},
		{"HLG", markTransfer(18), plan.ErrUnsupported, true},
		{"another size than queued", func(e *env) { e.req.ExpectBytes = 1 }, ErrReplaced, true},
		{"another time than queued", func(e *env) { e.req.ExpectMtime = 1 }, ErrReplaced, true},
		{"source changes during the conversion", func(e *env) {
			e.fakeFFmpeg(`ffmpeg "$@" && echo more >> '` + e.src() + `'`)
		}, nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t, animeClip, "ep.mkv", "anime-h265")
			tc.prepare(e)
			_, err := e.convert()
			if err == nil {
				t.Fatal("no error")
			}
			t.Log(err)
			if tc.want != nil && !errors.Is(err, tc.want) {
				t.Errorf("want %v", tc.want)
			}
			if Permanent(err) != tc.permanent {
				t.Errorf("permanent = %v", !tc.permanent)
			}
			e.untouched()
		})
	}
}

// NFS has no rename that refuses to overwrite, so this path runs there.
func TestLinkAndRemove(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	a, b, c := dir+"/a", dir+"/b", dir+"/c"
	must(errors.Join(os.WriteFile(a, []byte("a"), 0o600), os.WriteFile(b, []byte("b"), 0o600)))
	if err := linkAndRemove(a, b); !errors.Is(err, ErrExists) {
		t.Error(err)
	}
	if got, _ := os.ReadFile(b); string(got) != "b" {
		t.Error("overwritten")
	}
	must(linkAndRemove(a, c))
	if f := files(t, dir); !slices.Equal(f, []string{"b", "c"}) {
		t.Error(f)
	}
	must(os.Link(c, a)) // interrupted between the two steps
	must(linkAndRemove(a, c))
	must(os.Link(c, a))
	must(moveNoReplace(a, c))
	if f := files(t, dir); !slices.Equal(f, []string{"b", "c"}) {
		t.Error(f)
	}
}

// Files that are fine but unusual.
func TestUnusualSources(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, profile, want string
		args                []string
	}{
		{"full colour range", "gameplay-h265", "hevc/320x180/yuvj420p", []string{"-vf", "scale=in_range=tv:out_range=pc", "-pix_fmt", "yuvj420p", "-s", "320x180"}},
		{"full colour range, 10 bits", "anime-h265", "hevc/320x180/yuv420p10le", []string{"-vf", "scale=in_range=tv:out_range=pc", "-pix_fmt", "yuvj420p", "-s", "320x180"}},
		{"odd size", "anime-h265", "hevc/320x180/yuv420p10le", []string{"-vf", "scale=321:181", "-pix_fmt", "yuv444p"}},
		{"odd size, gameplay", "gameplay-h265", "hevc/852x480/yuv420p", []string{"-vf", "scale=853:480", "-pix_fmt", "yuv444p"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			clip := filepath.Join(t.TempDir(), "c.mkv")
			must(ffmpeg(append(append([]string{"-f", "lavfi", "-i", "testsrc2=s=640x360:r=24:d=2"}, tc.args...), "-c:v", "libx264", "-preset", "ultrafast", clip)...))
			e := newEnv(t, clip, "c.mkv", tc.profile)
			r := e.mustConvert()
			if got := e.streams(e.out(r.Output)); got != tc.want {
				t.Errorf("got %s, want %s", got, tc.want)
			}
			if slices.ContainsFunc(r.Warnings, func(w string) bool { return strings.HasPrefix(w, "ffmpeg") }) {
				t.Errorf("warnings: %q", r.Warnings)
			}
		})
	}
}

// Phones store portrait videos lying on their side, with a note to turn them.
func TestRotatedVideo(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, size, rotation, source, want string
	}{
		{"portrait", "640x360", "90", "h264 360x640", "hevc/360x640/yuv420p"},
		{"portrait, other side", "640x360", "-90", "h264 360x640", "hevc/360x640/yuv420p"},
		{"upside down", "640x360", "180", "h264 640x360", "hevc/640x360/yuv420p"},
		// Wide only while lying down, so it must not be scaled.
		{"narrower than the limit once turned", "2560x1440", "90", "h264 1440x2560", "hevc/1440x2560/yuv420p"},
		{"scaled after turning", "1440x2560", "90", "h264 2560x1440", "hevc/1920x1080/yuv420p"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			flat, clip := filepath.Join(dir, "flat.mp4"), filepath.Join(dir, "c.mp4")
			must(ffmpeg("-f", "lavfi", "-i", "testsrc2=s="+tc.size+":r=24:d=1", "-c:v", "libx264", "-preset", "ultrafast", flat))
			must(ffmpeg("-display_rotation", tc.rotation, "-i", flat, "-c", "copy", clip))
			e := newEnv(t, clip, "c.mp4", "gameplay-h265")
			e.req.Profile.Spec.Verify.VMAF = &v1alpha1.VMAFSpec{EveryNthFrame: 5}
			r := e.mustConvert()
			if got := e.streams(e.out(r.Output)); got != tc.want || r.SourceVideo != tc.source {
				t.Errorf("%s became %s, want %s and %s", r.SourceVideo, got, tc.source, tc.want)
			}
			// The score would be low if only one of the two pictures was turned.
			if r.VMAF == nil || r.VMAF.Mean < 80 {
				t.Errorf("VMAF %+v, warnings %q", r.VMAF, r.Warnings)
			}
			out, err := e.conv.prober().Probe(t.Context(), e.out(r.Output))
			must(err)
			if side := out.Streams[0].SideData; slices.ContainsFunc(side, func(d media.SideData) bool { return d.Rotation != 0 }) {
				t.Errorf("a player would turn it a second time: %+v", side)
			}
		})
	}
}

func TestNeverOverwrites(t *testing.T) {
	t.Parallel()
	e := newEnv(t, gameplayClip, "clip.mp4", "gameplay-h265")
	e.write(e.out("clip.mkv"), []byte("precious"))
	if _, err := e.convert(); !errors.Is(err, ErrExists) {
		t.Fatal(err)
	}
	// Also if the file appears while encoding.
	if err := os.Remove(e.out("clip.mkv")); err != nil {
		t.Fatal(err)
	}
	e.fakeFFmpeg(`ffmpeg "$@" && printf precious > '` + e.out("clip.mkv") + `'`)
	if _, err := e.convert(); !errors.Is(err, ErrExists) {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(e.out("clip.mkv")); string(data) != "precious" {
		t.Error("the existing file was changed")
	}
	if _, err := os.Stat(e.src()); err != nil {
		t.Error("the original was moved")
	}
}

func TestCancel(t *testing.T) {
	t.Parallel()
	e := newEnv(t, animeClip, "ep.mkv", "anime-h265")
	e.fakeFFmpeg(`exec sleep 60`)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	start := time.Now()
	if _, err := e.conv.Convert(ctx, e.req); !errors.Is(err, context.DeadlineExceeded) || Permanent(err) {
		t.Fatal(err)
	}
	if time.Since(start) > 8*time.Second {
		t.Error("cancelling took too long")
	}
	e.untouched()
}

func TestSecondRunIsLockedOut(t *testing.T) {
	t.Parallel()
	e := newEnv(t, animeClip, "ep.mkv", "anime-h265")
	if err := e.req.Folders.check("ep.mkv"); err != nil {
		t.Fatal(err)
	}
	j, err := openJob(e.req.Folders, "ep.mkv", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.convert(); err == nil || !strings.Contains(err.Error(), "another run") {
		t.Error(err)
	}
	j.close()
	e.mustConvert()
}

// Interrupt after each step of the publishing sequence, then run again.
func TestResume(t *testing.T) {
	t.Parallel()
	const encoded = "pretend this is a verified file"
	stage := func(t *testing.T) (*env, *job, *state) {
		e := newEnv(t, animeClip, "s/ep.mkv", "anime-h265")
		// Resuming must never encode again.
		e.fakeFFmpeg(`exit 1`)
		if err := e.req.Folders.check(e.req.Source); err != nil {
			t.Fatal(err)
		}
		j, err := openJob(e.req.Folders, e.req.Source, "")
		if err != nil {
			t.Fatal(err)
		}
		fi, _ := os.Stat(e.src())
		st := &state{Source: e.req.Source, SourceBytes: fi.Size(), SourceModTime: fi.ModTime(), Output: "s/ep.mkv",
			SourceVideo: "h264 320x180", OutputVideo: "hevc 320x180", Frames: 144, AverageFPS: 9.5, Elapsed: time.Hour}
		tmp := filepath.Join(e.req.Scratch, "x")
		e.write(tmp, []byte(encoded))
		if err := j.stage(context.Background(), tmp, st, 0o644); err != nil {
			t.Fatal(err)
		}
		return e, j, st
	}
	// Each step as finish does it.
	publishOnly := func(e *env, j *job, st *state) {
		st.Links = 1
		must(j.save(st))
		must(errors.Join(os.MkdirAll(filepath.Dir(e.out(st.Output)), 0o755), os.Link(j.staged(), e.out(st.Output))))
	}
	check := func(t *testing.T, e *env) {
		r := e.mustConvert()
		if r.Action != "resumed" {
			t.Error(r.Action)
		}
		// What the interrupted run measured is not lost.
		if r.SourceVideo != "h264 320x180" || r.OutputVideo != "hevc 320x180" || r.Frames != 144 || r.AverageFPS != 9.5 || r.Seconds < 3600 {
			t.Errorf("%+v", r)
		}
		e.published("s/ep.mkv")
		if _, err := os.Stat(filepath.Dir(e.src())); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("the empty source folder is still there: %v", err)
		}
		if data, _ := os.ReadFile(e.out("s/ep.mkv")); string(data) != encoded {
			t.Error("wrong content")
		}
	}
	t.Run("after staging", func(t *testing.T) {
		t.Parallel()
		e, j, _ := stage(t)
		j.close()
		check(t, e)
	})
	t.Run("after trashing the original", func(t *testing.T) {
		t.Parallel()
		e, j, st := stage(t)
		must(j.trash(e.src(), st))
		j.close()
		check(t, e)
	})
	t.Run("after publishing", func(t *testing.T) {
		t.Parallel()
		e, j, st := stage(t)
		must(j.trash(e.src(), st))
		publishOnly(e, j, st)
		j.close()
		check(t, e)
	})
	t.Run("after removing the empty source folder", func(t *testing.T) {
		t.Parallel()
		e, j, st := stage(t)
		must(j.trash(e.src(), st))
		publishOnly(e, j, st)
		st.Published = true
		must(j.save(st))
		j.removeEmptyFolders()
		j.close()
		check(t, e)
	})
	t.Run("after publishing, and Sonarr already took the file", func(t *testing.T) {
		t.Parallel()
		e, j, st := stage(t)
		must(j.trash(e.src(), st))
		publishOnly(e, j, st)
		must(os.Rename(e.out(st.Output), filepath.Join(t.TempDir(), "library.mkv")))
		j.close()
		if r := e.mustConvert(); r.Action != "resumed" {
			t.Error(r.Action)
		}
		if f := files(t, e.req.Folders.Output); len(f) != 0 {
			t.Errorf("published twice: %v", f)
		}
	})
	// A backup tool may give the staged file another name. That does not mean that it
	// was published.
	for _, trashed := range []bool{false, true} {
		t.Run(fmt.Sprintf("a backup links the staged file, original in the trash: %v", trashed), func(t *testing.T) {
			t.Parallel()
			e, j, st := stage(t)
			if trashed {
				must(j.trash(e.src(), st))
			}
			must(os.Link(j.staged(), filepath.Join(t.TempDir(), "backup")))
			j.close()
			check(t, e)
		})
	}
	t.Run("a newer source is converted after finishing the old one", func(t *testing.T) {
		t.Parallel()
		e, j, st := stage(t)
		must(j.trash(e.src(), st))
		data, _ := os.ReadFile(hevcClip)
		e.write(e.src(), data)
		j.close()
		e.conv.FFmpeg = "ffmpeg"
		// The old version now has the name, so the new one must fail loudly
		// and stay where it is.
		if _, err := e.convert(); !errors.Is(err, ErrExists) {
			t.Error(err)
		}
		if got, _ := os.ReadFile(e.out("s/ep.mkv")); string(got) != encoded {
			t.Error("the finished old version was not published")
		}
		must(os.Remove(e.out("s/ep.mkv"))) // Sonarr takes it
		if r := e.mustConvert(); r.Action != "converted" {
			t.Error(r.Action)
		}
	})
	t.Run("old trash is empty, a newer source exists, the staged file survives", func(t *testing.T) {
		t.Parallel()
		e, j, st := stage(t)
		must(j.trash(e.src(), st))
		must(os.RemoveAll(e.req.Folders.Trash))
		e.write(e.src(), []byte("newer, and broken"))
		j.close()
		if _, err := e.convert(); err == nil {
			t.Error("the broken newer file was accepted")
		}
		if got, _ := os.ReadFile(e.out("s/ep.mkv")); string(got) != encoded {
			t.Error("the only copy of the old version was lost")
		}
	})
	t.Run("stopped before noting the move to the trash, and a newer source exists", func(t *testing.T) {
		t.Parallel()
		e, j, st := stage(t)
		must(j.trash(e.src(), st))
		st.Trashed = false
		must(j.save(st))
		e.write(e.src(), []byte("newer, and broken"))
		j.close()
		if _, err := e.convert(); err == nil {
			t.Error("the broken newer file was accepted")
		}
		if got, _ := os.ReadFile(e.out("s/ep.mkv")); string(got) != encoded {
			t.Error("the result of the old version was lost")
		}
	})
	t.Run("staged file missing without a reason is an error", func(t *testing.T) {
		t.Parallel()
		e, j, st := stage(t)
		must(j.trash(e.src(), st))
		must(os.Remove(j.staged()))
		j.close()
		if _, err := e.convert(); err == nil {
			t.Error("reported success without an output")
		}
	})
	for _, trashed := range []bool{false, true} {
		t.Run(fmt.Sprintf("damaged staged file is not published, original in the trash: %v", trashed), func(t *testing.T) {
			t.Parallel()
			e, j, st := stage(t)
			original, err := os.ReadFile(e.src())
			must(err)
			where := e.src()
			if trashed {
				must(j.trash(e.src(), st))
				where = filepath.Join(e.req.Folders.Trash, st.Trash)
			}
			must(os.Truncate(j.staged(), st.OutputBytes-1))
			j.close()
			if _, err := e.convert(); err == nil {
				t.Error("accepted")
			}
			if f := files(t, e.req.Folders.Output); len(f) != 0 {
				t.Errorf("published: %v", f)
			}
			if got, err := os.ReadFile(where); err != nil || !bytes.Equal(got, original) {
				t.Errorf("the original is not where it was: %v", err)
			}
		})
	}
	t.Run("state pointing outside the folders is refused", func(t *testing.T) {
		t.Parallel()
		e, j, st := stage(t)
		st.Output = "../../evil.mkv"
		must(j.save(st))
		j.close()
		if _, err := e.convert(); err == nil {
			t.Error("accepted")
		}
	})
	t.Run("a late retry uses today's trash", func(t *testing.T) {
		t.Parallel()
		e, j, st := stage(t)
		e.write(e.out("s/ep.mkv"), []byte("in the way"))
		if err := j.finish(st); !errors.Is(err, ErrExists) {
			t.Fatal(err)
		}
		if st.Trash != "" {
			t.Error("the day was chosen too early")
		}
		must(os.Remove(e.out("s/ep.mkv")))
		j.close()
		if r := e.mustConvert(); !strings.HasPrefix(r.Trash, time.Now().Format(time.DateOnly)) {
			t.Error(r.Trash)
		}
	})
	t.Run("half-copied staging file is discarded", func(t *testing.T) {
		t.Parallel()
		e, j, _ := stage(t)
		must(os.Remove(j.stateFile()))
		j.close()
		e.conv.FFmpeg = "ffmpeg"
		if r := e.mustConvert(); r.Action != "converted" {
			t.Error(r.Action)
		}
		e.published("s/ep.mkv")
	})
	t.Run("source replaced before it was trashed", func(t *testing.T) {
		t.Parallel()
		e, j, _ := stage(t)
		data, _ := os.ReadFile(hevcClip)
		e.write(e.src(), data)
		j.close()
		e.conv.FFmpeg = "ffmpeg"
		if r := e.mustConvert(); r.Action != "converted" {
			t.Error(r.Action)
		}
		e.published("s/ep.mkv")
	})
}

func TestFolderChecks(t *testing.T) {
	root := t.TempDir()
	must(os.Mkdir(filepath.Join(root, "in"), 0o755))
	f := Folders{Input: root + "/in", Output: root + "/out", Staging: root + "/staging", Trash: root + "/trash"}
	if err := f.check("a/b.mkv"); err != nil {
		t.Error(err)
	}
	if f.check("../x.mkv") == nil {
		t.Error("escape accepted")
	}
	nested, missing := f, f
	nested.Staging = f.Output + "/.staging"
	missing.Input = root + "/typo"
	if nested.check("a") == nil {
		t.Error("staging inside output accepted")
	}
	if missing.check("a") == nil {
		t.Error("missing input accepted")
	}
	if _, err := os.Stat(missing.Input); err == nil {
		t.Error("input folder was created")
	}
	other := f
	other.Trash = "/dev/shm"
	if err := other.check("a"); err == nil || !strings.Contains(err.Error(), "filesystem") {
		t.Error(err)
	}
}

func TestShellQuote(t *testing.T) {
	want := []string{"a b", "it's", "", "$x", "plain-1.0"}
	out, err := exec.Command("bash", "-c", "printf '%s\\n' "+ShellQuote(want)).Output()
	if err != nil || string(out) != strings.Join(want, "\n")+"\n" {
		t.Errorf("%v %q", err, out)
	}
}

// A copied video keeps its stored size and the note to turn it.
func TestRotatedVideoIsKept(t *testing.T) {
	t.Parallel()
	for _, container := range []v1alpha1.Container{v1alpha1.ContainerMKV, v1alpha1.ContainerMP4} {
		clip := filepath.Join(t.TempDir(), "c.mp4")
		must(ffmpeg("-display_rotation", "90", "-i", hevcClip, "-c", "copy", clip))
		e := newEnv(t, clip, "c.mp4", "anime-h265")
		e.req.Profile.Spec.Container = container
		e.req.Profile.Spec.Video.X265.CRF = []v1alpha1.CRFRule{{Value: 5}}
		r := e.mustConvert()
		out, err := e.conv.prober().Probe(t.Context(), e.out(r.Output))
		must(err)
		if v := out.Streams[0]; !r.VideoKept || v.Width != 320 || !v.Rotated() || r.OutputVideo != "hevc 180x320" {
			t.Errorf("%s: kept %v, %d wide, turned %v, shown as %s", container, r.VideoKept, v.Width, v.Rotated(), r.OutputVideo)
		}
	}
}

// Some files have a picture in front of the video, without a mark.
func TestPictureInFrontOfTheVideo(t *testing.T) {
	t.Parallel()
	e := newEnv(t, animeClip, "c.mkv", "gameplay-h265")
	clip := func(limit ...string) {
		args := append([]string{"-f", "lavfi", "-i", "color=s=64x64:d=0.04", "-i", hevcClip, "-map", "0", "-map", "1:v", "-c:v:0", "mjpeg", "-c:v:1", "copy"}, limit...)
		must(ffmpeg(append(args, e.src())...))
	}
	clip("-frames:v:0", "1") // ffmpeg then stops before it writes the video
	if _, err := e.convert(); !errors.Is(err, ErrBadInput) {
		t.Errorf("a video without content: %v", err)
	}
	e.untouched()

	clip()
	preview, err := e.conv.Preview(t.Context(), e.req)
	must(err)
	r := e.mustConvert()
	if r.SourceVideo != "hevc 320x180" || preview.SourceVideo != r.SourceVideo {
		t.Errorf("source shown as %q, in a report as %q", r.SourceVideo, preview.SourceVideo)
	}
}

// Kubernetes may stop the pod after the last step, but before it could report the
// success, and then starts another one.
func TestSecondRunAfterSuccess(t *testing.T) {
	t.Parallel()
	for _, clip := range []string{animeClip, hevcClip} { // converted, moved
		e := newEnv(t, clip, "s/ep.mkv", "anime-h265")
		if clip == hevcClip {
			must(e.moveAll())
		}
		fi, err := os.Stat(e.src())
		must(err)
		e.req.ExpectBytes, e.req.ExpectMtime = fi.Size(), fi.ModTime().Unix()
		first := e.mustConvert()
		second := e.mustConvert()
		if second.Action != "resumed" || second.Output != first.Output || second.OutputBytes != first.OutputBytes || second.Trash != first.Trash {
			t.Errorf("first %+v, second %+v", first, second)
		}

		// The user put the original back to convert it again.
		must(os.Remove(e.out(first.Output)))
		data, err := os.ReadFile(clip)
		must(err)
		e.write(e.src(), data)
		must(os.Chtimes(e.src(), fi.ModTime(), fi.ModTime()))
		if third := e.mustConvert(); third.Action != first.Action {
			t.Errorf("put back: %+v", third)
		}
		// Another version of the file was never converted.
		other := e.req
		other.ExpectBytes++
		if _, err := e.conv.Convert(t.Context(), other); !errors.Is(err, ErrGone) || !Permanent(err) {
			t.Errorf("another version: %v", err)
		}
	}
}

// moveAll makes the profile move the file unchanged.
func (e *env) moveAll() error {
	size, err := resource.ParseQuantity("1Gi")
	e.req.Profile.Spec.Skip = []v1alpha1.SkipRule{{Codecs: []string{"hevc"}, MaxSize: &size}}
	return err
}

func TestPruneRecords(t *testing.T) {
	t.Parallel()
	e := newEnv(t, hevcClip, "ep.mkv", "anime-h265")
	must(e.moveAll())
	e.mustConvert()
	staging := e.req.Folders.Staging
	// A file that is finished, but not published yet, and a folder of somebody else.
	waiting := filepath.Join(staging, "waiting")
	e.write(filepath.Join(waiting, "output"), []byte("the only copy"))
	e.write(filepath.Join(waiting, "state.json"), []byte(`{"source":"x.mkv","trashed":true}`))
	e.write(filepath.Join(staging, "other", "notes.txt"), []byte("x"))
	want := []string{"other/notes.txt", "waiting/output", "waiting/state.json"}

	now := time.Now()
	must(PruneRecords(staging, time.Hour, now))
	if got := files(t, staging); len(got) != 4 {
		t.Errorf("removed too early: %v", got)
	}
	busy, err := openJob(e.req.Folders, "ep.mkv", "")
	must(err)
	must(PruneRecords(staging, time.Hour, now.Add(2*time.Hour)))
	if got := files(t, staging); len(got) != 5 { // and the lock
		t.Errorf("removed while in use: %v", got)
	}
	busy.close()
	must(PruneRecords(staging, time.Hour, now.Add(2*time.Hour)))
	if got := files(t, staging); !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}
