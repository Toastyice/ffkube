package convert

import (
	"errors"
	"math"
	"strings"
	"testing"

	"github.com/Toastyice/ffkube/api/v1alpha1"
	"github.com/Toastyice/ffkube/internal/media"
)

// loudnessOf measures one track with a command that is not from the plan.
func loudnessOf(t *testing.T, e *env, path, stream string) media.Loudness {
	t.Helper()
	got, err := e.conv.prober().Loudness(t.Context(), []string{"-hide_banner", "-nostats", "-i", path, "-map", "0:" + stream, "-af", "ebur128@t0=peak=true:framelog=quiet", "-f", "null", "-"})
	if err != nil {
		t.Fatal(err)
	}
	return got[0]
}

func leveled(audio v1alpha1.AudioSpec, target int32, peaks v1alpha1.PeaksPolicy) v1alpha1.AudioSpec {
	audio.Loudness = &v1alpha1.AudioLoudnessSpec{Target: target, Peaks: peaks}
	return audio
}

func TestLoudness(t *testing.T) {
	t.Parallel()
	const (
		quiet = "anoisesrc=c=pink:a=0.05:r=48000:s=1,aformat=channel_layouts=stereo"
		loud  = "anoisesrc=c=pink:a=0.9:r=48000:s=1,aformat=channel_layouts=stereo"
		// Short bangs in quiet sound, as in a film.
		bangs = "anoisesrc=c=pink:a=0.05:r=48000:s=1,volume='if(between(mod(t,1),0.5,0.52),12,1)':eval=frame,asetnsamples=480,aformat=channel_layouts="
	)
	stereo := v1alpha1.AudioSpec{AddStereo: &v1alpha1.AudioStereoSpec{Codec: "aac", Bitrate: "160k"}}
	for _, tc := range []struct {
		name, source, encoder string
		audio                 v1alpha1.AudioSpec
		stream                string
		least, most           float64 // LUFS
		warns                 bool
	}{
		{"quiet to aac", quiet, "flac", leveled(lossless("aac", "192k", 0), -23, ""), "1", -24, -22, false},
		{"quiet to opus", quiet, "flac", leveled(lossless("opus", "192k", 0), -23, ""), "1", -24, -22, false},
		{"quiet to ac3", quiet, "flac", leveled(lossless("ac3", "256k", 0), -23, ""), "1", -24, -22, false},
		{"quiet to eac3", quiet, "flac", leveled(lossless("eac3", "256k", 0), -23, ""), "1", -24, -22, false},
		{"loud", loud, "flac", leveled(lossless("aac", "192k", 0), -23, ""), "1", -24, -22, false},
		{"added stereo", strings.Replace(quiet, "=stereo", "=5.1(side)", 1), "ac3", leveled(stereo, -23, ""), "2", -24, -22, false},
		{"bangs", bangs + "stereo", "flac", leveled(lossless("aac", "192k", 0), -14, ""), "1", -40, -17, true},
		{"bangs are limited", bangs + "stereo", "flac", leveled(lossless("aac", "192k", 0), -20, "Limit"), "1", -23, -19, false},
		{"silence", "anullsrc=r=48000:cl=stereo", "flac", leveled(lossless("aac", "192k", 0), -14, "Limit"), "1", -80, -69, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			e := audioEnv(t, tc.source, tc.encoder, tc.audio)
			before := loudnessOf(t, e, e.src(), "1")
			r := e.mustConvert()
			got := loudnessOf(t, e, e.out(r.Output), tc.stream)
			t.Logf("%.1f LUFS, peak %.1f, became %.1f LUFS, peak %.1f", before.Average, before.Peak, got.Average, got.Peak)
			if got.Average < tc.least || got.Average > tc.most || got.Peak > 0.5 {
				t.Errorf("got %.1f LUFS, want %.0f to %.0f, and a peak of %.1f dB", got.Average, tc.least, tc.most, got.Peak)
			}
			if warned := strings.Contains(strings.Join(r.Warnings, "|"), "LUFS"); warned != tc.warns {
				t.Errorf("warnings %q", r.Warnings)
			}
			if tc.stream == "2" { // the surround track is copied
				if after := loudnessOf(t, e, e.out(r.Output), "1"); math.Abs(after.Average-before.Average) > 0.1 {
					t.Errorf("the copied track went from %.1f to %.1f LUFS", before.Average, after.Average)
				}
			}
		})
	}
}

func TestWrongLoudnessFailsTheConversion(t *testing.T) {
	t.Parallel()
	const quiet = "anoisesrc=c=pink:a=0.05:r=48000:s=1,aformat=channel_layouts=stereo"
	audio := leveled(lossless("aac", "192k", 0), -23, "")
	e := audioEnv(t, quiet, "flac", audio)
	e.fakeFFmpeg(`a=("$@"); for i in "${!a[@]}"; do a[i]="${a[i]/volume=*dB/anull}"; done; exec ffmpeg "${a[@]}"`)
	if _, err := e.convert(); !errors.Is(err, ErrVerify) || !strings.Contains(err.Error(), "LUFS, expected") {
		t.Errorf("got %v", err)
	}
	e.untouched()

	// Without a measurement, the file is converted as without the option.
	e.fakeFFmpeg(`case "$*" in *ebur128*) echo broken >&2; exit 1;; esac; exec ffmpeg "$@"`)
	r, err := e.convert()
	if err != nil || !strings.Contains(strings.Join(r.Warnings, "|"), "the volume was not changed, because the loudness could not be measured: ") {
		t.Errorf("%+v, %v", r, err)
	}
}
