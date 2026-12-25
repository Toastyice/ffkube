package convert

import (
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Toastyice/ffkube/api/v1alpha1"
)

// av1 changes a profile to the other encoder, with a fast preset.
func av1(s *v1alpha1.TranscodeProfileSpec) {
	s.Video.X265 = nil
	s.Video.SVTAV1 = &v1alpha1.SVTAV1Spec{Preset: 9, CRF: []v1alpha1.CRFRule{{Value: 30}}}
}

// ffmpeg only warns about an SVT-AV1 option it does not know, and the encoder does
// not write its settings into the video. So each option must change the video.
func TestSVTAV1UsesTheOptions(t *testing.T) {
	t.Parallel()
	clip := filepath.Join(t.TempDir(), "noise.mkv")
	must(ffmpeg("-f", "lavfi", "-i", "testsrc2=s=854x480:r=24:d=1.5,eq=brightness=-0.2,noise=alls=8:allf=t", "-c:v", "libx264", "-preset", "ultrafast", clip))
	video := func(t *testing.T, change func(*v1alpha1.SVTAV1Spec)) string {
		e := newEnv(t, clip, "c.mkv", "gameplay-h265")
		av1(&e.req.Profile.Spec)
		e.req.Profile.Spec.Video.SVTAV1.Preset = 8
		change(e.req.Profile.Spec.Video.SVTAV1)
		r := e.mustConvert()
		if len(r.Warnings) != 1 || !strings.Contains(r.Warnings[0], "no audio") {
			t.Errorf("warnings: %q", r.Warnings)
		}
		sum, err := exec.Command("ffmpeg", "-v", "error", "-i", e.out(r.Output), "-map", "0:v", "-c", "copy", "-f", "md5", "-").Output()
		must(err)
		return string(sum)
	}
	options := []struct {
		name   string
		change func(*v1alpha1.SVTAV1Spec)
	}{
		{"nothing set", func(*v1alpha1.SVTAV1Spec) {}},
		{"preset", func(x *v1alpha1.SVTAV1Spec) { x.Preset = 6 }},
		{"crf", func(x *v1alpha1.SVTAV1Spec) { x.CRF[0].Value = 63 }},
		{"tune VQ", func(x *v1alpha1.SVTAV1Spec) { x.Tune = v1alpha1.SVTAV1TuneVQ }},
		{"tune PSNR", func(x *v1alpha1.SVTAV1Spec) { x.Tune = v1alpha1.SVTAV1TunePSNR }},
		{"tune SSIM", func(x *v1alpha1.SVTAV1Spec) { x.Tune = v1alpha1.SVTAV1TuneSSIM }},
		{"film grain", func(x *v1alpha1.SVTAV1Spec) { x.FilmGrain = &v1alpha1.SVTAV1FilmGrain{Level: 50} }},
		{"film grain, denoised", func(x *v1alpha1.SVTAV1Spec) { x.FilmGrain = &v1alpha1.SVTAV1FilmGrain{Level: 50, Denoise: true} }},
		{"weakest variance boost", func(x *v1alpha1.SVTAV1Spec) { x.VarianceBoost = 1 }},
		{"strongest variance boost", func(x *v1alpha1.SVTAV1Spec) { x.VarianceBoost = 4 }},
		{"luminance bias", func(x *v1alpha1.SVTAV1Spec) { x.LuminanceBias = 100 }},
		{"ac bias", func(x *v1alpha1.SVTAV1Spec) { x.ACBias = "8.00" }},
		{"softer", func(x *v1alpha1.SVTAV1Spec) { x.Sharpness = -7 }},
		{"sharper", func(x *v1alpha1.SVTAV1Spec) { x.Sharpness = 7 }},
		{"fast decode 1", func(x *v1alpha1.SVTAV1Spec) { x.FastDecode = 1 }},
		{"fast decode 2", func(x *v1alpha1.SVTAV1Spec) { x.FastDecode = 2 }},
		{"keyframes", func(x *v1alpha1.SVTAV1Spec) { x.KeyframeSeconds = 1 }},
	}
	sums := make([]string, len(options))
	t.Run("encode", func(t *testing.T) { // ends when all have ended
		for i, tc := range options {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				sums[i] = video(t, tc.change)
			})
		}
	})
	for i, sum := range sums {
		same := ""
		if first := slices.Index(sums, sum); first < i {
			same = options[first].name
		}
		want := ""
		if options[i].name == "tune PSNR" { // the default
			want = "nothing set"
		}
		if same != want {
			t.Errorf("%q gives the same video as %q, want %q", options[i].name, same, want)
		}
	}
}

func TestSVTAV1Converts(t *testing.T) {
	t.Parallel()
	const (
		pattern = "testsrc2=s=640x360:r=24:d=2"
		tv      = "testsrc2=s=720x576:r=50:d=4,interlace=scan=tff"
	)
	for _, tc := range []struct {
		name, source, pixels, want string
		change                     func(*v1alpha1.TranscodeProfileSpec)
	}{
		{"mkv", pattern, "yuv420p", "av1/640x360/yuv420p", nil},
		{"10 bits", pattern, "yuv420p", "av1/640x360/yuv420p10le", func(s *v1alpha1.TranscodeProfileSpec) { s.Video.PixelFormat = "yuv420p10le" }},
		{"mp4", pattern, "yuv420p", "av1/640x360/yuv420p", mp4},
		{"scaled", pattern, "yuv420p", "av1/320x180/yuv420p", func(s *v1alpha1.TranscodeProfileSpec) { s.Video.MaxWidth = 320 }},
		{"odd size", "testsrc2=s=321x181:r=24:d=2", "yuv444p", "av1/320x180/yuv420p", nil},
		{"full colour range", pattern + ",scale=out_range=pc", "yuvj420p", "av1/640x360/yuv420p", nil},
		{"interlaced", tv, "yuv420p", "av1/720x576/yuv420p", func(s *v1alpha1.TranscodeProfileSpec) {
			s.Video.Interlaced = v1alpha1.InterlacedDeinterlace
			s.Video.Deinterlace = &v1alpha1.DeinterlaceSpec{Filter: v1alpha1.DeinterlaceBwdif, Output: v1alpha1.DeinterlaceDoubleRate}
			s.Video.SVTAV1.KeyframeSeconds = 2
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t, animeClip, "c.mkv", "gameplay-h265")
			flags := "0"
			if tc.source == tv {
				flags = "+ilme+ildct"
			}
			must(ffmpeg("-f", "lavfi", "-i", tc.source, "-pix_fmt", tc.pixels, "-c:v", "libx264", "-preset", "ultrafast", "-crf", "10", "-flags", flags, e.src()))
			av1(&e.req.Profile.Spec)
			if tc.change != nil {
				tc.change(&e.req.Profile.Spec)
			}
			e.req.Profile.Spec.Verify.VMAF = &v1alpha1.VMAFSpec{EveryNthFrame: 5}
			r := e.mustConvert()
			e.published(r.Output)
			out := e.out(r.Output)
			if got := e.streams(out); got != tc.want {
				t.Errorf("got %s, want %s", got, tc.want)
			}
			if r.VMAF == nil || r.VMAF.Mean < 85 {
				t.Errorf("score %+v", r.VMAF)
			}
			if len(r.Warnings) != 1 || !strings.Contains(r.Warnings[0], "no audio") {
				t.Errorf("warnings: %q", r.Warnings)
			}
			if got := probe(t, out, "stream=color_range"); (tc.pixels == "yuvj420p") != (got == "pc") {
				t.Errorf("colour range %q", got)
			}
			if tc.source == tv { // keyframes count in frames, and there are twice as many
				if got := probe(t, out, "packet=flags"); r.Frames != 200 || strings.Count(got, "K") != 2 {
					t.Errorf("%d frames, %d keyframes", r.Frames, strings.Count(got, "K"))
				}
			}
		})
	}
}

// An AV1 file is encoded again only if that saves enough.
func TestSVTAV1KeepsTheOriginalVideo(t *testing.T) {
	t.Parallel()
	for _, container := range []v1alpha1.Container{v1alpha1.ContainerMKV, v1alpha1.ContainerMP4} {
		e := newEnv(t, animeClip, "c.mkv", "gameplay-h265")
		must(ffmpeg("-i", hevcClip, "-c:v", "libsvtav1", "-preset", "9", "-crf", "60", "-c:a", "copy", e.src()))
		av1(&e.req.Profile.Spec)
		e.req.Profile.Spec.Container = container
		e.req.Profile.Spec.Video.SVTAV1.CRF[0].Value = 5
		e.req.Profile.Spec.Verify.MinSavingPercent = 5
		r := e.mustConvert()
		if got := e.streams(e.out(r.Output)); !r.VideoKept || !strings.HasPrefix(got, "av1/") {
			t.Errorf("%s: kept %v, %s", container, r.VideoKept, got)
		}
	}
}
