package convert

import (
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"testing"

	"github.com/Toastyice/ffkube/api/v1alpha1"
)

var similarity = regexp.MustCompile(`PSNR y:([0-9.]+)`)

// Less noise means that the result is closer to the video before noise was added.
func TestDenoise(t *testing.T) {
	t.Parallel()
	for name, change := range map[string]func(*v1alpha1.TranscodeProfileSpec){
		"8 bits":  func(s *v1alpha1.TranscodeProfileSpec) { s.Video.PixelFormat = "yuv420p" },
		"10 bits": func(s *v1alpha1.TranscodeProfileSpec) { s.Video.PixelFormat = "yuv420p10le" },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			// The random colours of gradients ignore the seed, so they are named.
			clean := filepath.Join(t.TempDir(), "clean.mkv")
			must(ffmpeg("-f", "lavfi", "-i", "gradients=s=320x180:r=24:d=1:speed=0.02:seed=1:nb_colors=2:c0=0x204060:c1=0xC08040:x0=0:y0=0:x1=320:y1=180,drawgrid=w=40:h=40:c=white,gblur=1,format=yuv420p", "-c:v", "ffv1", clean))
			convert := func(strength v1alpha1.DenoiseStrength) (psnr float64, bytes int64) {
				e := newEnv(t, animeClip, "film.mkv", "gameplay-h265")
				must(ffmpeg("-i", clean, "-vf", "noise=alls=10:allf=t:all_seed=1", "-c:v", "libx265", "-crf", "6", "-x265-params", "log-level=error", e.src()))
				spec := &e.req.Profile.Spec
				change(spec)
				spec.Video.X265.Preset = "veryfast"
				// The original has the same codec, but its noise.
				spec.Video.Denoise, spec.Verify.MinSavingPercent = strength, 0
				if strength != "" {
					spec.Verify.MinSavingPercent = 99
					spec.Verify.VMAF = &v1alpha1.VMAFSpec{EveryNthFrame: 5}
				}
				r := e.mustConvert()
				if r.VideoKept || strength != "" && (r.VMAF == nil || r.VMAF.Mean < 85) {
					t.Errorf("%q: %+v, score %+v", strength, r, r.VMAF)
				}
				text, err := exec.Command("ffmpeg", "-hide_banner", "-i", e.out(r.Output), "-i", clean, "-lavfi", "[0]format=yuv420p[a];[a][1]psnr", "-f", "null", "-").CombinedOutput()
				must(err)
				m := similarity.FindSubmatch(text)
				if m == nil {
					t.Fatalf("no result in %s", text)
				}
				psnr, err = strconv.ParseFloat(string(m[1]), 64)
				must(err)
				return psnr, r.OutputBytes
			}
			before, large := convert("")
			after, small := convert(v1alpha1.DenoiseMedium)
			t.Logf("%.1f dB and %d bytes, without noise %.1f dB and %d bytes", before, large, after, small)
			if after < before+0.5 || small > large*3/4 {
				t.Errorf("from %.1f dB and %d bytes to %.1f dB and %d bytes", before, large, after, small)
			}
		})
	}
}
