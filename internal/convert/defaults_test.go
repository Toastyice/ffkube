package convert

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Toastyice/ffkube/api/v1alpha1"
)

// defaultsEnv has English tracks as the default, and Japanese and German ones. The
// German subtitles have another flag, which must stay.
func defaultsEnv(t *testing.T, container v1alpha1.Container) *env {
	e := newEnv(t, animeClip, "a.mkv", "gameplay-h265")
	srt := filepath.Join(t.TempDir(), "s.srt")
	must(os.WriteFile(srt, []byte("1\n00:00:00,200 --> 00:00:00,900\nHello\n"), 0o600))
	must(ffmpeg("-i", hevcClip, "-f", "lavfi", "-i", "sine", "-i", srt, "-t", "2", "-map", "0:v", "-map", "1", "-map", "1", "-map", "2", "-map", "2",
		"-c:v", "copy", "-c:a", "aac", "-c:s", "srt", "-metadata:s:a:0", "language=eng", "-metadata:s:a:1", "language=jpn",
		"-metadata:s:s:0", "language=eng", "-metadata:s:s:1", "language=ger", "-disposition:a:0", "default", "-disposition:a:1", "0",
		"-disposition:s:0", "default", "-disposition:s:1", "hearing_impaired", e.src()))
	spec := &e.req.Profile.Spec
	spec.Container = container
	spec.Audio = v1alpha1.AudioSpec{WhenNoMatch: v1alpha1.NoMatchKeepAll, DefaultLanguages: []string{"jpn"}}
	spec.Subtitles.KeepLanguages, spec.Subtitles.DefaultLanguages = nil, []string{"fre", "ger"}
	spec.Verify.MinSavingPercent = 0
	return e
}

func TestDefaultTracks(t *testing.T) {
	t.Parallel()
	for _, container := range []v1alpha1.Container{v1alpha1.ContainerMKV, v1alpha1.ContainerMP4, v1alpha1.ContainerMOV} {
		for _, copied := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, video copied %v", container, copied), func(t *testing.T) {
				t.Parallel()
				e := defaultsEnv(t, container)
				spec := &e.req.Profile.Spec
				if copied {
					spec.Video = v1alpha1.VideoSpec{Copy: &v1alpha1.CopySpec{}}
				}
				r := e.mustConvert()
				e.published(r.Output)
				got := strings.Fields(probe(t, e.out(r.Output), "stream=codec_type:stream_disposition=default,hearing_impaired"))
				want := "audio|0|0 audio|1|0 subtitle|0|0 subtitle|1|1"
				if container == v1alpha1.ContainerMOV { // cannot store the other flag
					want = "audio|0|0 audio|1|0 subtitle|0|0 subtitle|1|0"
				}
				if strings.Join(got[1:], " ") != want {
					t.Errorf("got %q, want %q", got, want)
				}
			})
		}
	}
}

func TestWrongDefaultFailsTheConversion(t *testing.T) {
	t.Parallel()
	for _, change := range []string{"-disposition:2 0", "-disposition:1 default", "-disposition:4 0"} {
		e := defaultsEnv(t, v1alpha1.ContainerMKV)
		e.fakeFFmpeg(`exec ffmpeg "${@:1:$#-1}" ` + change + ` "${@: -1}"`)
		if _, err := e.convert(); !errors.Is(err, ErrVerify) || !strings.Contains(err.Error(), "default track") {
			t.Errorf("%s: got %v", change, err)
		}
		e.untouched()
	}
}
