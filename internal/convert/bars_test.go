package convert

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Toastyice/ffkube/api/v1alpha1"
)

func TestBlackBars(t *testing.T) {
	t.Parallel()
	const wide, tall = "testsrc2=s=640x272:r=10", "testsrc2=s=360x360:r=10"
	for _, tc := range []struct {
		name, source, flags string
		seconds             int
		change              func(*v1alpha1.TranscodeProfileSpec)
		size                string
		again               bool
	}{
		{"wide", wide + ",pad=640:360:0:44", "", 4, nil, "640x272", false},
		{"wide and long", wide + ",pad=640:360:0:44", "", 70, nil, "640x272", false},
		{"tall", tall + ",pad=640:360:140:0", "", 4, nil, "360x360", false},
		{"no bars", "testsrc2=s=640x360:r=10", "", 4, nil, "640x360", false},
		{"black", "color=black:s=640x360:r=10", "", 4, nil, "640x360", false},
		{"noise in the bars", wide + ",pad=640:360:0:44,noise=alls=8:allf=t", "-crf 18", 4, nil, "640x272", false},
		{"full colour range", wide + ",pad=640:360:0:44,scale=out_range=pc,format=yuvj420p", "", 4, nil, "640x272", false},
		{"text in a bar is seen at once", wide + ",pad=640:360:0:44,drawbox=x=310:y=330:w=14:h=8:color=white:t=fill:enable='between(t,2,2.3)'", "", 4, nil, "640x294", false},
		{"scaled", wide + ",pad=640:360:0:44", "", 4, func(s *v1alpha1.TranscodeProfileSpec) { s.Video.MaxWidth = 320 }, "320x136", false},
		{"with a score", wide + ",pad=640:360:0:44", "", 4, func(s *v1alpha1.TranscodeProfileSpec) { s.Verify.VMAF = &v1alpha1.VMAFSpec{EveryNthFrame: 5} }, "640x272", false},
		{"with samples", wide + ",pad=640:360:0:44", "", 4, func(s *v1alpha1.TranscodeProfileSpec) {
			s.Video.TargetVMAF = &v1alpha1.TargetVMAFSpec{Score: 90, MinCRF: 18, MaxCRF: 32}
		}, "640x272", false},
		{"interlaced", "testsrc2=s=720x432:r=50,pad=720:576:0:72,interlace=scan=tff", "-flags +ilme+ildct", 4, func(s *v1alpha1.TranscodeProfileSpec) {
			s.Video.Interlaced = v1alpha1.InterlacedDeinterlace
		}, "720x436", false}, // interlacing blurs a line into each bar
		{"10-bit", wide + ",pad=640:360:0:44,format=yuv420p10le", "", 4, nil, "640x272", false},
		{"stretched pixels", "testsrc2=s=720x432:r=10,pad=720:576:0:72,setsar=64/45", "", 4, nil, "720x432", false},

		// Between the places that it looks at. The first is a scene in a taller format.
		{"another format", "testsrc2=s=640x360:r=10,drawbox=y=0:h=44:w=640:color=black:t=fill:enable='not(between(t,30.2,30.4))',drawbox=y=316:h=44:w=640:color=black:t=fill:enable='not(between(t,30.2,30.4))'",
			"-g 1000 -sc_threshold 0", 70, nil, "640x360", true},
		{"text later", wide + ",pad=640:360:0:44,drawbox=x=310:y=330:w=14:h=8:color=white:t=fill:enable='between(t,30.2,30.4)'",
			"-g 1000 -sc_threshold 0", 70, nil, "640x294", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t, animeClip, "film.mkv", "gameplay-h265")
			args := append([]string{"-f", "lavfi", "-i", tc.source, "-t", fmt.Sprint(tc.seconds), "-c:v", "libx264", "-preset", "veryfast"}, strings.Fields(tc.flags)...)
			must(ffmpeg(append(args, e.src())...))
			spec := &e.req.Profile.Spec
			spec.Video.BlackBars = v1alpha1.BlackBarsCrop
			if tc.change != nil {
				tc.change(spec)
			}
			var r *Result
			if tc.again { // the preview cannot know that
				var err error
				if r, err = e.convert(); err != nil {
					t.Fatal(err)
				}
			} else {
				r = e.mustConvert()
			}
			e.published("film.mkv")
			if r.OutputVideo != "hevc "+tc.size {
				t.Errorf("got %s, want %s", r.OutputVideo, tc.size)
			}
			if again := strings.Contains(strings.Join(r.Warnings, "|"), "encoded again"); again != tc.again {
				t.Errorf("warnings %q", r.Warnings)
			}
			if spec.Verify.VMAF != nil && (r.VMAF == nil || r.VMAF.Mean < 85) {
				t.Errorf("the score compares other parts of the picture: %+v", r.VMAF)
			}
			if spec.Video.TargetVMAF != nil && r.CRF == 0 {
				t.Errorf("no crf was chosen: %q", r.Warnings)
			}
		})
	}
}

// The original has the same codec and is smaller, but still has its bars.
func TestCutBarsAreWorthIt(t *testing.T) {
	t.Parallel()
	e := newEnv(t, animeClip, "film.mkv", "gameplay-h265")
	must(ffmpeg("-f", "lavfi", "-i", "testsrc2=s=640x272:r=10:d=4,pad=640:360:0:44", "-c:v", "libx265", "-crf", "45", "-x265-params", "log-level=error", e.src()))
	spec := &e.req.Profile.Spec
	spec.Video.BlackBars, spec.Verify.MinSavingPercent = v1alpha1.BlackBarsCrop, 50
	if r := e.mustConvert(); r.VideoKept || r.OutputVideo == "hevc 640x360" {
		t.Errorf("%+v", r)
	}
}

// A phone stores an upright video lying on its side. The bars are where they are shown.
func TestBlackBarsOfTurnedVideo(t *testing.T) {
	t.Parallel()
	e := newEnv(t, animeClip, "film.mp4", "gameplay-h265")
	plain := filepath.Join(t.TempDir(), "plain.mkv")
	must(ffmpeg("-f", "lavfi", "-i", "testsrc2=s=640x272:r=10:d=4,pad=640:360:0:44", "-c:v", "libx264", plain))
	must(ffmpeg("-display_rotation", "90", "-i", plain, "-c", "copy", e.src()))
	e.req.Profile.Spec.Video.BlackBars = v1alpha1.BlackBarsCrop
	if r := e.mustConvert(); r.OutputVideo != "hevc 272x640" {
		t.Errorf("got %s", r.OutputVideo)
	}
}

// If ffmpeg does not watch the bars, nobody knows whether something was lost.
func TestUnwatchedBarsFail(t *testing.T) {
	t.Parallel()
	e := newEnv(t, animeClip, "film.mkv", "gameplay-h265")
	must(ffmpeg("-f", "lavfi", "-i", "testsrc2=s=640x272:r=10:d=4,pad=640:360:0:44", "-c:v", "libx264", e.src()))
	e.req.Profile.Spec.Video.BlackBars = v1alpha1.BlackBarsCrop
	e.fakeFFmpeg(`for a; do shift; case "$a" in cropdetect*crop=*) a="crop=${a##*crop=}";; esac; set -- "$@" "$a"; done; exec ffmpeg "$@"`)
	if _, err := e.convert(); err == nil || !strings.Contains(err.Error(), "black bars") {
		t.Errorf("got %v", err)
	}
	e.untouched()

	// It watches, but does not cut. The width is the same, so only the height shows it.
	e.fakeFFmpeg(`for a; do shift; case "$a" in cropdetect*,crop=*) a="${a%,crop=*}";; esac; set -- "$@" "$a"; done; exec ffmpeg "$@"`)
	if _, err := e.convert(); err == nil || !strings.Contains(err.Error(), "360 high, expected 272") {
		t.Errorf("got %v", err)
	}
	e.untouched()
}

// The crf that was measured for the first try must not be reported for the second one, which
// could not be measured.
func TestSecondTryForgetsTheCRF(t *testing.T) {
	t.Parallel()
	e := newEnv(t, animeClip, "film.mkv", "gameplay-h265")
	must(ffmpeg("-f", "lavfi", "-i", "testsrc2=s=320x136:r=5,pad=320:180:0:22,drawbox=x=150:y=165:w=14:h=8:color=white:t=fill:enable='between(t,30.2,30.4)'",
		"-t", "70", "-c:v", "libx264", "-preset", "veryfast", "-g", "1000", "-sc_threshold", "0", e.src()))
	spec := &e.req.Profile.Spec
	spec.Video.BlackBars = v1alpha1.BlackBarsCrop
	spec.Video.TargetVMAF = &v1alpha1.TargetVMAFSpec{Score: 80, MinCRF: 18, MaxCRF: 32}
	mark := filepath.Join(t.TempDir(), "first")
	e.fakeFFmpeg(`case "$*" in *cropdetect*,crop=*) touch ` + mark + `;; *libvmaf*) if [ -e ` + mark + ` ]; then exit 1; fi;; esac; exec ffmpeg "$@"`)
	r, err := e.convert()
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(r.Warnings, "|"); r.CRF != 0 || !strings.Contains(got, "encoded again") || !strings.Contains(got, "of the profile was used") {
		t.Errorf("crf %d, warnings %q", r.CRF, got)
	}
}
