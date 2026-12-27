package plan

import (
	"strings"
	"testing"

	"github.com/Toastyice/ffkube/api/v1alpha1"
	"github.com/Toastyice/ffkube/internal/media"
)

func TestDenoise(t *testing.T) {
	for strength, want := range map[v1alpha1.DenoiseStrength]string{"": "", "Light": "hqdn3d=3:2:5:4", "Medium": "hqdn3d=6:4:9:7", "Strong": "hqdn3d=10:7:14:11"} {
		spec := load(t, "anime-h265")
		spec.Video.Denoise = strength
		p, err := Build(file(900*mib, video("h264", 1920, 1080)), spec, Options{})
		if err != nil || arg(p, "-vf") != want || p.Denoised != (want != "") {
			t.Errorf("%q: got %q, %v", strength, arg(p, "-vf"), err)
		}
		if p.KeepVideo("").Denoised {
			t.Errorf("%q: the copied video has less noise", strength)
		}
	}

	v := video("hevc", 3840, 2160)
	v.Transfer, v.Picture = "smpte2084", media.Area{X: 0, Y: 280, Width: 3840, Height: 1600}
	spec := cropping(t)
	spec.Video.HDR, spec.Video.MaxWidth, spec.Video.Denoise = v1alpha1.HDRToneMap, 1920, v1alpha1.DenoiseLight
	p, err := Build(file(900*mib, v), spec, Options{})
	if err != nil || !strings.HasPrefix(arg(p, "-vf"), "crop=3840:1600:0:280,scale=1920:-2,hqdn3d=3:2:5:4,setparams=") {
		t.Errorf("wrong order: %v, %v", p, err)
	}
}
