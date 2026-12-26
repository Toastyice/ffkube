package convert

import (
	"math"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Toastyice/ffkube/api/v1alpha1"
)

func withTarget(e *env, score, lowest, highest int32) {
	e.req.Profile.Spec.Video.TargetVMAF = &v1alpha1.TargetVMAFSpec{Score: score, MinCRF: lowest, MaxCRF: highest}
	e.req.Profile.Spec.Verify.VMAF = &v1alpha1.VMAFSpec{EveryNthFrame: 1}
}

// A short clip is measured as a whole, so the score of the result must be the target.
func TestTargetVMAF(t *testing.T) {
	t.Parallel()
	crf := []v1alpha1.CRFRule{{Value: 20}}
	for name, set := range map[string]func(*v1alpha1.VideoSpec){
		"x265": func(*v1alpha1.VideoSpec) {},
		"x264": func(v *v1alpha1.VideoSpec) {
			v.X265, v.X264 = nil, &v1alpha1.X264Spec{Preset: "veryfast", CRF: crf}
		},
		"svtav1": func(v *v1alpha1.VideoSpec) { v.X265, v.SVTAV1 = nil, &v1alpha1.SVTAV1Spec{Preset: 9, CRF: crf} },
		"vp9":    func(v *v1alpha1.VideoSpec) { v.X265, v.VP9 = nil, &v1alpha1.VP9Spec{Speed: 4, CRF: crf} },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t, animeClip, "ep.mkv", "anime-h265")
			set(&e.req.Profile.Spec.Video)
			target := int32(85)
			if name == "svtav1" || name == "vp9" { // their numbers mean something else
				target = 95
			}
			withTarget(e, target, 5, 50)
			var stages []string
			e.conv.Progress = func(p Progress) {
				if p.Stage == StageSampling && p != (Progress{Stage: StageSampling}) {
					t.Errorf("progress %+v", p)
				}
				if !slices.Contains(stages, p.Stage) {
					stages = append(stages, p.Stage)
				}
			}
			r := e.mustConvert()
			e.published("ep.mkv")
			if r.CRF <= 5 || r.CRF >= 50 || r.VMAF == nil || r.VMAF.Mean < float64(target)-0.5 || r.VMAF.Mean > float64(target)+3 || len(r.Warnings) != 0 {
				t.Errorf("crf %d, score %+v, warnings %q", r.CRF, r.VMAF, r.Warnings)
			}
			if want := []string{StageChecking, StageSampling, StageEncoding}; !slices.Equal(stages[:3], want) {
				t.Errorf("stages %v", stages)
			}
		})
	}
}

// The samples of a long video must be compared with the same pictures of the original.
// Any other ones would give a low score.
func TestTargetVMAFWithSamples(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"film.mkv", "film.ts", "film.mp4"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t, animeClip, name, "anime-h265")
			must(ffmpeg("-f", "lavfi", "-i", "testsrc2=s=320x180:r=24000/1001:d=65", "-c:v", "libx264", "-preset", "ultrafast", "-crf", "10", "-g", "250", e.src()))
			e.req.Profile.Spec.Video.X265.Preset = "ultrafast"
			withTarget(e, 95, 19, 25)
			r := e.mustConvert()
			if r.CRF <= 19 || r.CRF >= 25 || r.VMAF == nil || math.Abs(r.VMAF.Mean-95) > 1 {
				t.Errorf("crf %d, score %+v, warnings %q", r.CRF, r.VMAF, r.Warnings)
			}
			e.published(strings.TrimSuffix(name, filepath.Ext(name)) + ".mkv")
		})
	}
}

func TestTargetVMAFThatCannotBeMet(t *testing.T) {
	t.Parallel()
	t.Run("lowest crf", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t, animeClip, "ep.mkv", "anime-h265")
		withTarget(e, 99, 40, 45)
		r := e.mustConvert()
		if r.CRF != 40 || len(r.Warnings) != 1 || !strings.Contains(r.Warnings[0], "only reach VMAF") {
			t.Errorf("crf %d, warnings %q", r.CRF, r.Warnings)
		}
	})
	t.Run("samples fail", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t, animeClip, "ep.mkv", "anime-h265")
		withTarget(e, 90, 10, 30)
		e.fakeFFmpeg(`case "$*" in *sample.mkv*) echo broken >&2; exit 1;; esac; exec ffmpeg "$@"`)
		r := e.mustConvert()
		e.published("ep.mkv")
		if r.CRF != 0 || len(r.Warnings) != 1 || !strings.Contains(r.Warnings[0], "crf 20 of the profile") || !strings.Contains(r.Warnings[0], "broken") {
			t.Errorf("crf %d, warnings %q", r.CRF, r.Warnings)
		}
	})
	t.Run("HDR", func(t *testing.T) {
		t.Parallel()
		e := hdrEnv(t, "film.mkv", hdr10Tags, hdr10Data)
		withTarget(e, 90, 10, 30)
		r := e.mustConvert()
		if r.CRF != 0 || !strings.Contains(strings.Join(r.Warnings, "\n"), "because VMAF was not made for HDR") {
			t.Errorf("crf %d, warnings %q", r.CRF, r.Warnings)
		}
	})
}
