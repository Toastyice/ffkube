package convert

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Toastyice/ffkube/api/v1alpha1"
	"github.com/Toastyice/ffkube/internal/media"
)

// changingTS returns a recording whose second half was encoded with other settings,
// and one whose settings only repeat.
func changingTS(t *testing.T, encoder, options, first, second string) (changing, steady string) {
	t.Helper()
	dir := t.TempDir()
	half := func(name, params, offset string) []byte {
		path := filepath.Join(dir, name)
		must(ffmpeg("-f", "lavfi", "-i", "testsrc2=s=320x180:r=24:d=2", "-c:v", encoder, "-preset", "medium", "-g", "12", "-crf", "40",
			options, params, "-output_ts_offset", offset, "-f", "mpegts", path))
		data, err := os.ReadFile(path)
		must(err)
		return data
	}
	a, b, a2 := half("a.ts", first, "2"), half("b.ts", second, "4"), half("a2.ts", first, "4")
	changing, steady = filepath.Join(dir, "changing.ts"), filepath.Join(dir, "steady.ts")
	must(os.WriteFile(changing, append(append([]byte{}, a...), b...), 0o600))
	must(os.WriteFile(steady, append(append([]byte{}, a...), a2...), 0o600))
	return changing, steady
}

func changingHEVC(t *testing.T) (changing, steady string) {
	return changingTS(t, "libx265", "-x265-params", "log-level=error:repeat-headers=1:aq-mode=1:ref=1",
		"log-level=error:repeat-headers=1:ref=4:bframes=6:no-sao=1:ctu=32:weightp=0")
}

func decodeErrors(t *testing.T, path string) string {
	t.Helper()
	out, err := exec.Command("ffmpeg", "-v", "error", "-i", path, "-map", "0:v", "-f", "null", "-").CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	return string(out)
}

func TestParameterSetsChange(t *testing.T) {
	t.Parallel()
	p := media.Prober{FFprobe: "ffprobe", FFmpeg: "ffmpeg"}
	hevc, steadyHEVC := changingHEVC(t)
	h264, steadyH264 := changingTS(t, "libx264", "-x264-params", "ref=1:bframes=0", "ref=5:bframes=2:cabac=0")
	want := map[string]bool{hevc: true, steadyHEVC: false, h264: true, steadyH264: false,
		hevcClip: false, animeClip: false, gameplayClip: false}
	for _, path := range []string{hevc, h264, steadyHEVC, steadyH264} { // the same in a file with a header
		mkv := path + ".mkv"
		must(ffmpeg("-i", path, "-c", "copy", mkv))
		want[mkv] = want[path]
	}
	for path, changes := range want {
		info, err := p.Probe(t.Context(), path)
		must(err)
		got, err := p.ParameterSetsChange(t.Context(), path, info.OfType("video")[0])
		if err != nil || got != changes {
			t.Errorf("%s: got %v, %v, want %v", filepath.Base(path), got, err, changes)
		}
	}
	if _, err := p.ParameterSetsChange(t.Context(), "/nonexistent.ts", media.Stream{Codec: "hevc"}); err == nil {
		t.Error("a missing file must be an error, not an answer")
	}
}

// With the tag hvc1, ffmpeg removes the second set of settings from a copy. It
// reports nothing, and the number of frames is right, but half of them are broken.
func TestKeptVideoIsNotBroken(t *testing.T) {
	t.Parallel()
	changing, steady := changingHEVC(t)
	for _, tc := range []struct {
		name, source string
		container    v1alpha1.Container
		kept         bool
	}{
		{"mp4", changing, v1alpha1.ContainerMP4, false},
		{"mov", changing, v1alpha1.ContainerMOV, false},
		{"mkv", changing, v1alpha1.ContainerMKV, true},
		{"steady mp4", steady, v1alpha1.ContainerMP4, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t, tc.source, "tv.ts", "gameplay-h265")
			spec := &e.req.Profile.Spec
			spec.Container = tc.container
			spec.Video.X265.CRF = []v1alpha1.CRFRule{{Value: 5}} // much larger than the source
			spec.Verify.MinSavingPercent = 5
			r := e.mustConvert()
			if r.VideoKept != tc.kept || !strings.Contains(strings.Join(r.Warnings, "\n"), "times larger than the original") {
				t.Errorf("kept %v, warnings %q", r.VideoKept, r.Warnings)
			}
			if problems := decodeErrors(t, e.out(r.Output)); problems != "" {
				t.Errorf("the result is damaged:\n%.500s", problems)
			}
		})
	}
}
