package convert

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Toastyice/ffkube/api/v1alpha1"
)

func TestReadScores(t *testing.T) {
	var table strings.Builder
	table.WriteString("Frame,motion,vmaf,\n")
	for i := range 200 { // two bad frames are the worst 1%
		v := 90
		if i == 50 || i == 51 {
			v = 10
		}
		fmt.Fprintf(&table, "%d,1.5,%d,\n", i*5, v)
	}
	got, err := readScores(strings.NewReader(table.String()))
	if err != nil || got.Low != 90 || got.Mean != 89.2 {
		t.Errorf("got %+v, %v", got, err)
	}
	for _, bad := range []string{"", "Frame,vmaf,\n", "Frame,motion,\n1,2,\n", "Frame,vmaf,\n1,x,\n"} {
		if got, err := readScores(strings.NewReader(bad)); err == nil {
			t.Errorf("%q: got %+v, want an error", bad, got)
		}
	}
}

// The gameplay clip is scaled down and has an uneven frame rate, so a wrong
// size or wrong pairs of frames would give a low score.
func TestVMAF(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		clip, source, profile string
		container             v1alpha1.Container
	}{
		{animeClip, "ep.mkv", "anime-h265", "mkv"},
		{gameplayClip, "clip.mp4", "gameplay-h265", "mkv"},
		{gameplayClip, "clip.mp4", "gameplay-h265", "mp4"},
	} {
		t.Run(tc.profile+" "+string(tc.container), func(t *testing.T) {
			t.Parallel()
			score := func(crf int32) Score {
				e := newEnv(t, tc.clip, tc.source, tc.profile)
				e.req.Profile.Spec.Container = tc.container
				e.req.Profile.Spec.Video.X265.CRF = []v1alpha1.CRFRule{{Value: crf}}
				e.req.Profile.Spec.Verify.VMAF = &v1alpha1.VMAFSpec{EveryNthFrame: 10}
				e.req.Scratch = filepath.Join(e.req.Scratch, `it's [a], b:c;\d`)
				must(os.MkdirAll(e.req.Scratch, 0o755))
				var scoring []Progress
				e.conv.Progress = func(p Progress) {
					if p.Stage == StageScoring {
						scoring = append(scoring, p)
					}
				}
				r := e.mustConvert()
				e.published(r.Output)
				if r.VMAF == nil || len(r.Warnings) != 0 {
					t.Fatalf("no score: %+v", r)
				}
				if len(scoring) < 2 || slices.ContainsFunc(scoring, func(p Progress) bool { return p.Percent != 100 || p.FPS != 0 }) {
					t.Errorf("progress %+v", scoring)
				}
				return *r.VMAF
			}
			good, bad := score(12), score(45)
			if good.Mean < 90 || good.Low < 85 || good.Low > good.Mean || bad.Mean > good.Mean-10 {
				t.Errorf("crf 12: %+v, crf 45: %+v", good, bad)
			}
		})
	}
}

func TestFailedVMAFKeepsTheResult(t *testing.T) {
	t.Parallel()
	e := newEnv(t, animeClip, "ep.mkv", "anime-h265")
	e.req.Profile.Spec.Verify.VMAF = &v1alpha1.VMAFSpec{EveryNthFrame: 5}
	e.fakeFFmpeg(`case "$*" in *libvmaf*) echo broken >&2; exit 1;; esac; exec ffmpeg "$@"`)
	r := e.mustConvert()
	e.published("ep.mkv")
	if r.VMAF != nil || len(r.Warnings) != 1 || !strings.Contains(r.Warnings[0], "broken") {
		t.Errorf("%+v", r)
	}
}

func TestVMAFIsSkippedIfFramesAreMissing(t *testing.T) {
	t.Parallel()
	e := newEnv(t, animeClip, "ep.mkv", "anime-h265")
	e.req.Profile.Spec.Verify.VMAF = &v1alpha1.VMAFSpec{EveryNthFrame: 5}
	e.fakeFFmpeg(`for a; do shift; [ "$a" = -preset ] && set -- "$@" -frames:v 140; set -- "$@" "$a"; done; exec ffmpeg "$@"`)
	r := e.mustConvert()
	if r.Frames != 140 || r.VMAF != nil || len(r.Warnings) != 1 {
		t.Errorf("%+v", r)
	}
}
