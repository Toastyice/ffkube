package convert

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Toastyice/ffkube/api/v1alpha1"
	"github.com/Toastyice/ffkube/internal/media"
	"github.com/Toastyice/ffkube/internal/plan"
)

func ffv1(s *v1alpha1.TranscodeProfileSpec) {
	s.Container = v1alpha1.ContainerMKV
	s.Video = v1alpha1.VideoSpec{FFV1: &v1alpha1.FFV1Spec{}, HDR: v1alpha1.HDRKeep, Interlaced: v1alpha1.InterlacedIgnore}
}

const noisy = "testsrc2=s=320x180:r=24:d=2,noise=alls=8:allf=t"

// ffv1Env has a source that is made with these arguments.
func ffv1Env(t *testing.T, name string, args ...string) *env {
	t.Helper()
	e := newEnv(t, animeClip, name, "anime-h265")
	ffv1(&e.req.Profile.Spec)
	must(ffmpeg(append(args, e.src())...))
	return e
}

// allPixels decodes a video in a way of its own, so that the test does not depend on
// the check that it tests.
func allPixels(t *testing.T, path string) string {
	t.Helper()
	file := filepath.Join(t.TempDir(), "hash")
	must(ffmpeg("-noautorotate", "-i", path, "-map", "0:v:0", "-c:v", "rawvideo", "-fps_mode", "passthrough", "-f", "framehash", file))
	data, err := os.ReadFile(file)
	must(err)
	var out []string
	for line := range strings.Lines(string(data)) {
		if f := strings.Split(line, ","); !strings.HasPrefix(line, "#") {
			out = append(out, f[4]+f[5]) // without the times, which each container rounds differently
		}
	}
	if len(out) == 0 {
		t.Fatal("no frames")
	}
	return strings.Join(out, "\n")
}

// losslessly converts, and compares source and result.
func (e *env) losslessly() *Result {
	e.Helper()
	want := allPixels(e.T, e.src())
	r := e.mustConvert()
	if allPixels(e.T, e.out(r.Output)) != want {
		e.Error("the pixels changed")
	}
	e.published(r.Output)
	return r
}

// Every format that the plan accepts must really stay as it is.
func TestFFV1KeepsEveryPixel(t *testing.T) {
	t.Parallel()
	for _, format := range plan.FFV1Formats {
		t.Run(format, func(t *testing.T) {
			t.Parallel()
			var e *env
			clip := []string{"-f", "lavfi", "-i", "testsrc2=s=160x90:r=10:d=1,noise=alls=8:allf=t,format=" + format}
			if strings.HasPrefix(format, "yuvj") {
				e = ffv1Env(t, "c.mkv", append(clip, "-c:v", "libx264", "-preset", "ultrafast")...)
			} else {
				e = ffv1Env(t, "c.nut", append(clip, "-c:v", "rawvideo")...)
			}
			if got := probe(t, e.src(), "stream=pix_fmt"); got != format {
				t.Fatalf("the source has %s", got)
			}
			r := e.losslessly()
			if want, got := strings.Replace(format, "yuvj", "yuv", 1), probe(t, e.out(r.Output), "stream=codec_name,pix_fmt"); got != "ffv1|"+want {
				t.Errorf("got %s", got)
			}
		})
	}
}

func TestFFV1(t *testing.T) {
	t.Parallel()
	x264 := []string{"-c:v", "libx264", "-preset", "ultrafast"}
	const labels = "stream=width,height,sample_aspect_ratio,color_range,color_space,color_transfer,color_primaries,field_order"
	for _, tc := range []struct {
		name, file, filter string
		args               []string
		labels             string
	}{
		{"10 bits with the full range", "c.mkv", noisy + ",format=yuv420p10le",
			[]string{"-color_range", "pc", "-c:v", "libx265", "-preset", "ultrafast", "-x265-params", "log-level=error:pools=1:range=full"}, "320|180|1:1|pc|unknown|unknown|unknown|progressive"},
		{"odd size", "c.nut", noisy + ",format=yuv444p,crop=319:179:0:0:exact=1", []string{"-c:v", "rawvideo"}, "319|179|1:1|tv|unknown|unknown|unknown|progressive"},
		{"a DVD", "c.ts", "testsrc2=s=720x576:r=50:d=2,interlace,setsar=16/15", []string{"-c:v", "mpeg2video", "-flags", "+ilme+ildct", "-b:v", "6M"}, "720|576|16:15|tv|unknown|unknown|unknown|tb"},
		{"colours", "c.mov", noisy + ",format=yuv422p10le,setparams=color_primaries=bt709:color_trc=bt709:colorspace=bt709:range=tv", []string{"-c:v", "prores_ks"}, "320|180|1:1|tv|bt709|bt709|bt709|progressive"},
		{"DV", "c.avi", "testsrc2=s=720x576:r=25:d=1,setsar=16/15,format=yuv420p", []string{"-c:v", "dvvideo"}, "720|576|16:15|tv|unknown|unknown|unknown|bt"},
		{"changing times", "c.mkv", noisy + ",select='not(eq(mod(n,7),3))'", append([]string{"-fps_mode", "vfr"}, x264...), "320|180|1:1|tv|unknown|unknown|unknown|progressive"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			e := ffv1Env(t, tc.file, append([]string{"-f", "lavfi", "-i", tc.filter}, tc.args...)...)
			r := e.losslessly()
			if got := probe(t, e.out(r.Output), labels); got != tc.labels {
				t.Errorf("got  %s\nwant %s", got, tc.labels)
			}
			if len(r.Warnings) > 1 { // it has no audio
				t.Errorf("warnings %q", r.Warnings)
			}
		})
	}
	t.Run("with all other tracks", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t, animeClip, "c.mkv", "anime-h265")
		ffv1(&e.req.Profile.Spec)
		e.req.Profile.Spec.Audio = v1alpha1.AudioSpec{}
		e.req.Profile.Spec.Subtitles = v1alpha1.SubtitleSpec{}
		var mu sync.Mutex
		var stages []string
		e.conv.Progress = func(p Progress) {
			mu.Lock()
			defer mu.Unlock()
			if len(stages) == 0 || stages[len(stages)-1] != p.Stage {
				stages = append(stages, p.Stage)
			}
		}
		r := e.losslessly()
		if got := e.streams(e.out(r.Output)); got != "ffv1/320x180/yuv420p flac/jpn ac3/eng subrip/eng subrip/deu ttf" {
			t.Errorf("got %s", got)
		}
		if got := strings.Join(stages, " "); !strings.Contains(got, "Encoding Verifying Comparing Publishing") || r.Frames != 144 {
			t.Errorf("stages %s, %d frames", got, r.Frames)
		}
	})
	t.Run("turned", func(t *testing.T) {
		t.Parallel()
		flat := filepath.Join(t.TempDir(), "flat.mp4")
		must(ffmpeg("-f", "lavfi", "-i", noisy+",format=yuv422p", "-c:v", "libx264", "-preset", "ultrafast", flat))
		e := ffv1Env(t, "c.mp4", "-display_rotation", "90", "-i", flat, "-c", "copy")
		r := e.losslessly()
		if r.OutputVideo != "ffv1 180x320" { // what a player shows
			t.Errorf("got %s", r.OutputVideo)
		}
	})
	for _, name := range []string{"film.mkv", "film.ts"} {
		t.Run("HDR10 "+name, func(t *testing.T) {
			t.Parallel()
			e := hdrEnv(t, name, hdr10Tags, hdr10Data)
			ffv1(&e.req.Profile.Spec)
			e.losslessly() // checkOutput compares the HDR data
		})
	}
}

// joined makes a recording whose second half has other settings. Nothing in it is
// damaged, so ffmpeg has no reason to complain.
func joined(t *testing.T, first, second string) *env {
	t.Helper()
	dir := t.TempDir()
	var all []byte
	for _, filter := range []string{first, second} {
		part := filepath.Join(dir, "part.h264")
		must(ffmpeg("-f", "lavfi", "-i", filter, "-c:v", "libx264", "-preset", "ultrafast", part))
		data, err := os.ReadFile(part)
		must(err)
		all = append(all, data...)
	}
	whole := filepath.Join(dir, "whole.h264")
	must(os.WriteFile(whole, all, 0o600))
	return ffv1Env(t, "c.ts", "-framerate", "24", "-i", whole, "-c", "copy")
}

// damaged overwrites several places of the video data. ffmpeg misses about one in eight
// in H.264, and not the same ones on amd64 and arm64, so one place is not enough.
func damaged(t *testing.T, name string, args ...string) *env {
	t.Helper()
	e := ffv1Env(t, name, append([]string{"-f", "lavfi", "-i", noisy}, args...)...)
	scramble(e.src())
	return e
}

func scramble(path string) {
	data, err := os.ReadFile(path)
	must(err)
	for at := 2; at < 10; at++ {
		for i := range 200 {
			data[len(data)*at/10+i] ^= byte(i*37 + 91)
		}
	}
	must(os.WriteFile(path, data, 0o644))
}

// What cannot be proven to be the same must stay where it is.
func TestFFV1RefusesSources(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		make func(*testing.T) *env
		want error
		text string
	}{
		{"the size changes", func(t *testing.T) *env { return joined(t, noisy, strings.Replace(noisy, "320x180", "640x360", 1)) }, plan.ErrUnsupported, "changes inside the video"},
		{"the pixel format changes", func(t *testing.T) *env { return joined(t, noisy+",format=yuv420p", noisy+",format=yuv422p10le") }, plan.ErrUnsupported, "changes inside the video"},
		{"a full range, then another format", func(t *testing.T) *env { return joined(t, noisy+",format=yuvj420p", noisy+",format=yuv422p10le") }, ErrVerify, ""},
		{"damaged H.264", func(t *testing.T) *env { return damaged(t, "c.mkv", "-c:v", "libx264", "-preset", "fast") }, ErrBadInput, "hide the damage"},
		{"damaged MPEG-2", func(t *testing.T) *env { return damaged(t, "c.mkv", "-c:v", "mpeg2video", "-b:v", "3M") }, ErrBadInput, "hide the damage"},
		{"damaged FFV1", func(t *testing.T) *env { return damaged(t, "c.mkv", "-c:v", "ffv1", "-level", "3", "-g", "1") }, ErrBadInput, "slice CRC mismatch"},
		{"trimmed without encoding", func(t *testing.T) *env {
			whole := filepath.Join(t.TempDir(), "whole.mp4")
			must(ffmpeg("-f", "lavfi", "-i", noisy, "-c:v", "libx264", "-preset", "ultrafast", whole))
			return ffv1Env(t, "c.mp4", "-ss", "0.5", "-i", whole, "-c", "copy")
		}, plan.ErrUnsupported, "trimmed"},
		{"other pixel format", func(t *testing.T) *env {
			return ffv1Env(t, "c.nut", "-f", "lavfi", "-i", noisy+",format=rgb24", "-c:v", "rawvideo")
		}, plan.ErrUnsupported, "rgb24"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			e := tc.make(t)
			_, err := e.convert()
			if !Permanent(err) || !errors.Is(err, tc.want) || !strings.Contains(err.Error(), tc.text) {
				t.Errorf("got %v", err)
			}
			t.Log(err)
			e.untouched()
		})
	}
}

// It depends on the damage whether ffmpeg calls it an error or only warns.
func TestFFV1RefusesRepairedPictures(t *testing.T) {
	t.Parallel()
	e := ffv1Env(t, "c.mkv", "-f", "lavfi", "-i", noisy, "-c:v", "libx264", "-preset", "ultrafast")
	e.fakeFFmpeg(`echo "[vist#0:0/h264 @ 0x7f90594e6a00] [dec:h264 @ 0x7f90594e3200] [warning] corrupt decoded frame" >&2; exec ffmpeg "$@"`)
	_, err := e.convert()
	if !errors.Is(err, ErrBadInput) || !strings.Contains(err.Error(), "hide the damage") {
		t.Errorf("got %v", err)
	}
	e.untouched()
}

// withFilter lets ffmpeg change the pictures that go to the encoder, but not those of
// the checksum, as a fault of ffmpeg would.
func (e *env) withFilter(filter string) {
	e.fakeFFmpeg(`n=(); for a in "$@"; do [ "$a" = "-level:0" ] && n+=(-filter:0 "` + filter + `"); n+=("$a"); done; exec ffmpeg "${n[@]}"`)
}

func TestFFV1ProofFindsEveryDifference(t *testing.T) {
	t.Parallel()
	for name, change := range map[string]func(*env){
		"one pixel of one frame": func(e *env) { e.withFilter("drawbox=x=5:y=5:w=1:h=1:color=white:enable='eq(n,10)'") },
		"two frames swapped":     func(e *env) { e.withFilter("shuffleframes=1 0") },
		"one frame more":         func(e *env) { e.withFilter("tpad=stop=1:stop_mode=clone") },
		"another colour label":   func(e *env) { e.withFilter("setparams=color_primaries=bt2020") },
		"a damaged result": func(e *env) {
			// ffmpeg finds the wrong checksum in the file, but ends normally.
			e.fakeFFmpeg(`ffmpeg "$@" || exit; for o in "$@"; do case "$o" in file:*encoded.mkv) case "$*" in *-level:0*)
				printf '\377\000\377\125' | dd of="${o#file:}" bs=1 seek=300000 conv=notrunc 2>/dev/null;; esac;; esac; done`)
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := ffv1Env(t, "c.mkv", "-f", "lavfi", "-i", noisy+",setparams=color_primaries=bt709", "-c:v", "libx264", "-preset", "ultrafast")
			change(e)
			_, err := e.convert()
			if !errors.Is(err, ErrVerify) || !Permanent(err) {
				t.Errorf("got %v", err)
			}
			t.Log(err)
			e.untouched()
		})
	}
}

func TestFFV1FitsTheDisk(t *testing.T) {
	t.Parallel()
	e := ffv1Env(t, "c.mkv", "-f", "lavfi", "-i", noisy, "-c:v", "libx264", "-preset", "ultrafast")
	e.req.KeepOriginal = true
	size := e.mustConvert().OutputBytes
	must(os.RemoveAll(e.req.Folders.Output))
	must(os.RemoveAll(e.req.Folders.Staging))
	e.conv.ScratchLimit = size / 2
	if _, err := e.convert(); !errors.Is(err, ErrTooLarge) {
		t.Errorf("got %v", err)
	}
	e.untouched()
	// The checksum next to the result needs next to nothing.
	e.conv.ScratchLimit = size + size/100
	e.mustConvert()
}

func TestFFV1ComparisonCanBeCancelled(t *testing.T) {
	t.Parallel()
	e := ffv1Env(t, "c.mkv", "-f", "lavfi", "-i", noisy, "-c:v", "libx264", "-preset", "ultrafast")
	e.fakeFFmpeg(`case "$*" in *-level:0*) exec ffmpeg "$@";; esac; exec sleep 60`)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	e.conv.Progress = func(p Progress) {
		if p.Stage == StageComparing {
			time.AfterFunc(300*time.Millisecond, cancel)
		}
	}
	began := time.Now()
	if _, err := e.conv.Convert(ctx, e.req); !errors.Is(err, context.Canceled) || Permanent(err) {
		t.Errorf("got %v", err)
	}
	if took := time.Since(began); took > 30*time.Second {
		t.Errorf("it took %s", took)
	}
	e.untouched()
}

// minSavingPercent keeps an FFV1 video that is already as small. That is proven too.
func TestFFV1KeepsTheOriginalVideo(t *testing.T) {
	t.Parallel()
	source := []string{"-f", "lavfi", "-i", noisy, "-c:v", "ffv1", "-level", "3", "-g", "48", "-slices", "6"}
	t.Run("kept", func(t *testing.T) {
		t.Parallel()
		e := ffv1Env(t, "c.avi", source...)
		e.req.Profile.Spec.Verify.MinSavingPercent = 20
		if r := e.losslessly(); !r.VideoKept {
			t.Errorf("%+v", r)
		}
	})
	t.Run("encoded again", func(t *testing.T) {
		t.Parallel()
		e := ffv1Env(t, "c.avi", source...)
		e.req.Profile.Spec.Verify.MinSavingPercent = 0
		if r := e.losslessly(); r.VideoKept {
			t.Errorf("%+v", r)
		}
	})
	t.Run("the copy is damaged", func(t *testing.T) {
		t.Parallel()
		e := ffv1Env(t, "c.avi", source...)
		e.req.Profile.Spec.Verify.MinSavingPercent = 20
		e.fakeFFmpeg(`ffmpeg "$@" || exit; for o in "$@"; do case "$o" in file:*remuxed.mkv) case "$*" in *-c:0*)
			printf '\377\000\377\125' | dd of="${o#file:}" bs=1 seek=300000 conv=notrunc 2>/dev/null;; esac;; esac; done`)
		if _, err := e.convert(); !errors.Is(err, ErrVerify) {
			t.Errorf("got %v", err)
		}
		e.untouched()
	})
}

func TestCheckLabels(t *testing.T) {
	source := media.Stream{Range: "tv", Primaries: "bt709", Transfer: "bt709", Matrix: "bt709", FieldOrder: "tb", PixelShape: "16:15",
		SideData: []media.SideData{{Type: "Display Matrix", Rotation: -90}}}
	for name, tc := range map[string]struct {
		change func(source, have *media.Stream)
		ok     bool
	}{
		"nothing":                  {func(_, _ *media.Stream) {}, true},
		"range":                    {func(_, h *media.Stream) { h.Range = "pc" }, false},
		"primaries":                {func(_, h *media.Stream) { h.Primaries = "" }, false},
		"transfer":                 {func(_, h *media.Stream) { h.Transfer = "bt2020-10" }, false},
		"matrix":                   {func(_, h *media.Stream) { h.Matrix = "smpte170m" }, false},
		"range was not known":      {func(s, _ *media.Stream) { s.Range = "" }, true},
		"matrix was not known":     {func(s, _ *media.Stream) { s.Matrix = "unknown" }, true},
		"no longer interlaced":     {func(_, h *media.Stream) { h.FieldOrder = "progressive" }, false},
		"interlaced was not known": {func(s, _ *media.Stream) { s.FieldOrder = "" }, true},
		"same rotation":            {func(_, h *media.Stream) { h.SideData = []media.SideData{{Rotation: 270}} }, true},
		"rotation lost":            {func(_, h *media.Stream) { h.SideData = nil }, false},
		"shape nearly the same":    {func(_, h *media.Stream) { h.PixelShape = "1067:1000" }, true},
		"shape lost":               {func(_, h *media.Stream) { h.PixelShape = "1:1" }, false},
		"shape was not known":      {func(s, h *media.Stream) { s.PixelShape, h.PixelShape = "0:1", "1:1" }, true},
	} {
		s, h := source, source
		tc.change(&s, &h)
		if err := checkLabels(s, h); (err == nil) != tc.ok {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestReadHash(t *testing.T) {
	sum := strings.Repeat("ab", 32)
	line := "0,     8985600, " + sum
	for _, tc := range []struct {
		text string
		ok   bool
	}{
		{"#format: stream checksums\n" + line + "\n", true},
		{line + ", S=2,       88, 7743bcbc\n", true}, // HDR data
		{"", false},
		{"#only: comments\n", false},
		{line + "\n" + line + "\n", false},
		{"0, 8985600\n", false},
		{"0, 0, " + sum + "\n", false},
		{"0, 8985600, abcdef\n", false},
	} {
		file := filepath.Join(t.TempDir(), "h")
		must(os.WriteFile(file, []byte(tc.text), 0o600))
		if got, err := readHash(file); (err == nil) != tc.ok || tc.ok && got != (pixels{8985600, sum}) {
			t.Errorf("%q: got %v, %v", tc.text, got, err)
		}
	}
	if !slices.Contains(plan.FFV1Formats, "yuv420p") {
		t.Error("the list of formats is empty")
	}
}
