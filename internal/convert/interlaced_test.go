package convert

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/Toastyice/ffkube/api/v1alpha1"
	"github.com/Toastyice/ffkube/internal/plan"
)

func TestInterlaced(t *testing.T) {
	t.Parallel()
	const (
		tv    = "testsrc2=s=720x576:r=50:d=4,interlace=scan=tff"
		film  = "testsrc2=s=720x576:r=25:d=4,setfield=tff" // whole pictures with a wrong label
		h264  = "libx264"
		mpeg2 = "mpeg2video"
	)
	filter := func(f v1alpha1.DeinterlaceFilter) func(*v1alpha1.TranscodeProfileSpec) {
		return func(s *v1alpha1.TranscodeProfileSpec) { s.Video.Deinterlace = &v1alpha1.DeinterlaceSpec{Filter: f} }
	}
	for _, tc := range []struct {
		name, file, source, codec string
		flags                     string
		interlaced                bool
		change                    func(*v1alpha1.TranscodeProfileSpec)
	}{
		{"tv", "tv.ts", tv, mpeg2, "+ilme+ildct", true, nil},
		{"bottom half first", "tv.mkv", "testsrc2=s=720x576:r=50:d=4,interlace=scan=bff", mpeg2, "+ilme+ildct", true, nil},
		{"without a label", "tv.mkv", tv + ",setfield=prog", h264, "0", true, nil},
		{"scaled", "tv.mkv", tv, h264, "+ilme+ildct", true, func(s *v1alpha1.TranscodeProfileSpec) { s.Video.MaxWidth = 480 }},
		{"with a score, as mp4", "tv.mkv", tv, h264, "+ilme+ildct", true, func(s *v1alpha1.TranscodeProfileSpec) {
			mp4(s)
			s.Verify.VMAF = &v1alpha1.VMAFSpec{EveryNthFrame: 5}
		}},
		// The original must not come back only because it is small.
		{"already H.265", "tv.mkv", tv, "libx265", "+ilme+ildct", true, func(s *v1alpha1.TranscodeProfileSpec) { s.Verify.MinSavingPercent = 99 }},
		{"yadif", "tv.mkv", tv, h264, "+ilme+ildct", true, filter(v1alpha1.DeinterlaceYadif)},
		{"w3fdif", "tv.mkv", tv, h264, "+ilme+ildct", true, filter(v1alpha1.DeinterlaceW3fdif)},
		{"estdif", "tv.mkv", tv, h264, "+ilme+ildct", true, filter(v1alpha1.DeinterlaceEstdif)},
		{"film with a wrong label", "film.mkv", film, h264, "+ilme+ildct", false, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t, animeClip, tc.file, "gameplay-h265")
			must(ffmpeg("-f", "lavfi", "-i", tc.source, "-c:v", tc.codec, "-b:v", "8M", "-flags", tc.flags, e.src()))
			if tc.change != nil {
				tc.change(&e.req.Profile.Spec)
			}
			if tc.interlaced {
				e.req.Profile.Spec.Video.Interlaced = v1alpha1.InterlacedRefuse
				if _, err := e.convert(); !errors.Is(err, plan.ErrUnsupported) {
					t.Errorf("Refuse: got %v", err)
				}
				e.untouched()
			}
			e.req.Profile.Spec.Video.Interlaced = v1alpha1.InterlacedDeinterlace
			r := e.mustConvert()
			info, err := e.conv.prober().Probe(t.Context(), e.out(r.Output))
			must(err)
			v := info.Streams[0]
			f, err := e.conv.prober().CountFields(t.Context(), info, v)
			must(err)
			if v.LabelledInterlaced() || r.VideoKept || r.Frames != 100 {
				t.Errorf("label %q, %+v", v.FieldOrder, r)
			}
			// The test picture has fine patterns, so this is not 0, see scanOf in the plan.
			if first, second := max(f.TopFirst, f.BottomFirst), min(f.TopFirst, f.BottomFirst); first > f.Progressive && second*4 < first {
				t.Errorf("still interlaced: %+v", f)
			}
			if r.VMAF == nil && e.req.Profile.Spec.Verify.VMAF != nil || r.VMAF != nil && r.VMAF.Mean < 80 {
				t.Errorf("score %+v", r.VMAF)
			}
		})
	}
}

// Without the setting nobody looks at the pictures, and only the label gives a hint.
func TestInterlacedIsIgnoredByDefault(t *testing.T) {
	t.Parallel()
	e := newEnv(t, animeClip, "tv.mkv", "gameplay-h265")
	must(ffmpeg("-f", "lavfi", "-i", "testsrc2=s=720x576:r=50:d=4,interlace=scan=tff", "-c:v", "libx264", "-flags", "+ilme+ildct", e.src()))
	e.fakeFFmpeg(`exec ffmpeg "$@"`)
	script, err := os.ReadFile(e.conv.FFmpeg)
	must(err)
	must(os.WriteFile(e.conv.FFmpeg, bytes.Replace(script, []byte("*idet*) "), []byte("*idet*) exit 1;"), 1), 0o755))
	r := e.mustConvert()
	e.published("tv.mkv")
	if len(r.Warnings) != 2 || !strings.Contains(r.Warnings[0], "marked as interlaced") { // the second: no audio
		t.Errorf("warnings %q", r.Warnings)
	}
}

// A recording can start with a normal announcement, so the whole length counts.
func TestInterlacedPartOfALongVideo(t *testing.T) {
	t.Parallel()
	e := newEnv(t, animeClip, "tv.mkv", "gameplay-h265")
	must(ffmpeg("-f", "lavfi", "-i", "testsrc2=s=320x180:r=25:d=20", "-f", "lavfi", "-i", "testsrc2=s=320x180:r=50:d=60,interlace=scan=tff",
		"-filter_complex", "[0][1]concat=n=2:v=1", "-r", "25", "-c:v", "libx264", "-preset", "ultrafast", "-flags", "+ilme+ildct", e.src()))
	info, err := e.conv.prober().Probe(t.Context(), e.src())
	must(err)
	f, err := e.conv.prober().CountFields(t.Context(), info, info.Streams[0])
	must(err)
	// Two of eight places are in the first 20 seconds. There, either half may seem to
	// come first.
	if f.TopFirst < 290 || f.TopFirst > 390 || f.BottomFirst > 60 {
		t.Errorf("got %+v", f)
	}
}

// Clips with little motion or much noise, which ffmpeg alone often gets wrong.
func TestInterlacedIsRecognised(t *testing.T) {
	t.Parallel()
	const (
		size  = "=s=720x480:r="
		noise = ",noise=alls=12:allf=t"
		tv    = "60000/1001%s,format=yuv420p,interlace=scan=tff"
		film  = "24000/1001%s,format=yuv420p,telecine=pattern=23"
		whole = "30000/1001%s,format=yuv420p,setfield=tff"
	)
	for _, tc := range []struct {
		name, source, rate, extra string
		interlaced, film          bool
	}{
		{"tv patterns", "testsrc2", tv, "", true, false},
		{"tv zoom", "mandelbrot", tv, "", true, false},
		{"tv slow", "testsrc", tv, "", true, false},
		{"tv noisy", "testsrc", tv, noise, true, false},
		{"film patterns", "testsrc2", film, "", true, true},
		{"film zoom", "mandelbrot", film, "", true, true},
		{"film slow", "testsrc", film, "", true, true},
		{"film noisy", "testsrc", film, noise, true, true},
		{"normal patterns", "testsrc2", whole, "", false, false},
		{"normal slow", "testsrc", whole, "", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t, animeClip, "tv.mkv", "gameplay-h265")
			must(ffmpeg("-f", "lavfi", "-i", tc.source+size+fmt.Sprintf(tc.rate, tc.extra), "-t", "4",
				"-c:v", "mpeg2video", "-q:v", "4", "-flags", "+ilme+ildct", e.src()))
			for output, want := range map[v1alpha1.DeinterlaceOutput]bool{"SameRate": true, "RestoreFilm": tc.film || !tc.interlaced} {
				e.req.Profile.Spec.Video.Interlaced = v1alpha1.InterlacedDeinterlace
				e.req.Profile.Spec.Video.Deinterlace = &v1alpha1.DeinterlaceSpec{Filter: "bwdif", Output: output}
				info, pl, err := e.conv.Plan(t.Context(), e.src(), e.req.Profile)
				if (err == nil) != want || err == nil && pl.Deinterlaced != tc.interlaced {
					t.Errorf("%s: got %+v, %v for %+v", output, pl, err, info.Streams[0].Fields)
				}
			}
		})
	}
}

func TestDeinterlaceOutput(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		output       v1alpha1.DeinterlaceOutput
		source, rate string
		frames       int64
	}{
		{"DoubleRate", "testsrc2=s=720x576:r=50,interlace=scan=tff", "50/1", 200},
		{"RestoreFilm", "testsrc2=s=720x480:r=24000/1001,telecine=pattern=23", "24000/1001", 96},
	} {
		for _, format := range []v1alpha1.Container{"mkv", "mp4"} {
			t.Run(string(tc.output)+" "+string(format), func(t *testing.T) {
				t.Parallel()
				e := newEnv(t, animeClip, "tv.mkv", "gameplay-h265")
				must(ffmpeg("-f", "lavfi", "-i", tc.source, "-t", "4", "-c:v", "mpeg2video", "-q:v", "2", "-flags", "+ilme+ildct", e.src()))
				s := &e.req.Profile.Spec
				s.Container, s.Video.Interlaced = format, v1alpha1.InterlacedDeinterlace
				s.Video.Deinterlace = &v1alpha1.DeinterlaceSpec{Filter: "bwdif", Output: tc.output}
				s.Verify.VMAF = &v1alpha1.VMAFSpec{EveryNthFrame: 5}
				var last int32
				e.conv.Progress = func(p Progress) {
					if p.Stage == StageEncoding {
						last = p.Percent
					}
				}
				r := e.mustConvert()
				if diff := r.Frames - tc.frames; diff < -1 || diff > 1 || last < 98 {
					t.Errorf("%d frames, want %d; progress ended at %d%%", r.Frames, tc.frames, last)
				}
				if got := probe(t, e.out(r.Output), "stream=avg_frame_rate"); got != tc.rate {
					t.Errorf("frame rate %s, want %s", got, tc.rate)
				}
				if r.VMAF == nil || r.VMAF.Mean < 80 {
					t.Errorf("score %+v, warnings %q", r.VMAF, r.Warnings)
				}
			})
		}
	}
	t.Run("missing frames are noticed", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t, animeClip, "tv.mkv", "gameplay-h265")
		must(ffmpeg("-f", "lavfi", "-i", "testsrc2=s=720x576:r=50,interlace=scan=tff", "-t", "4", "-c:v", "mpeg2video", "-q:v", "2", "-flags", "+ilme+ildct", e.src()))
		s := &e.req.Profile.Spec
		s.Video.Interlaced = v1alpha1.InterlacedDeinterlace
		s.Video.Deinterlace = &v1alpha1.DeinterlaceSpec{Filter: "bwdif", Output: "DoubleRate"}
		e.fakeFFmpeg(`a=("$@"); for i in "${!a[@]}"; do a[i]=${a[i]/send_field/send_frame}; done; exec ffmpeg "${a[@]}"`)
		if _, err := e.convert(); !errors.Is(err, ErrVerify) {
			t.Errorf("got %v", err)
		}
		e.untouched()
	})
}

// A skip rule for interlaced video looks at the pictures, although the profile itself
// ignores the matter.
func TestSkipInterlaced(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, source, action string }{
		{"interlaced without a label", "testsrc2=s=720x576:r=50:d=4,interlace=scan=tff,setfield=prog", "moved"},
		{"whole pictures", "testsrc2=s=720x576:r=25:d=4", "converted"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t, animeClip, "tv.mkv", "gameplay-h265")
			must(ffmpeg("-f", "lavfi", "-i", tc.source, "-c:v", "mpeg2video", "-b:v", "8M", e.src()))
			e.req.Profile.Spec.Skip = []v1alpha1.SkipRule{{Codecs: []string{"mpeg2video"}, Interlaced: new(true)}}
			if r := e.mustConvert(); r.Action != tc.action {
				t.Errorf("got %+v", r)
			}
		})
	}
}
