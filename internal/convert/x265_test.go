package convert

import (
	"bytes"
	"os"
	"strings"
	"testing"

	"github.com/Toastyice/ffkube/api/v1alpha1"
)

// ffmpeg accepts unknown x265 options with only a warning, and x265 silently
// changes some values. But x265 writes what it really used into the video.
func TestX265UsesTheOptions(t *testing.T) {
	off := false
	for _, tc := range []struct {
		name string
		x265 v1alpha1.X265Spec
		want string
	}{
		{"everything", v1alpha1.X265Spec{Preset: "slow", Tune: "animation", AQMode: v1alpha1.X265AQAutoVarianceDark, AQStrength: "0.7",
			PsyRd: "1.2", PsyRdoq: "3.4", Deblock: &v1alpha1.X265Deblock{TC: -1, Beta: -2}, SAO: &off, StrongIntraSmoothing: &off, BFrames: new(int32(7))},
			"aq-mode=3 aq-strength=0.70 psy-rd=1.20 psy-rdoq=3.40 deblock=-1:-2 no-sao no-strong-intra-smoothing bframes=7"},
		{"most bframes with ultrafast", v1alpha1.X265Spec{Preset: "ultrafast", BFrames: new(int32(4))}, "bframes=4"},
		{"most bframes with superfast", v1alpha1.X265Spec{Preset: "superfast", BFrames: new(int32(8))}, "bframes=8"},
		{"weakest preset for psyRdoq", v1alpha1.X265Spec{Preset: "slow", Tune: "psnr", PsyRdoq: "50"}, "psy-rdoq=50.00"},
		{"aq where the preset turns it off", v1alpha1.X265Spec{Preset: "superfast", AQMode: v1alpha1.X265AQVariance, AQStrength: "3"}, "aq-mode=1 aq-strength=3.00"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t, animeClip, "ep.mkv", "anime-h265")
			tc.x265.CRF = []v1alpha1.CRFRule{{Value: 30}}
			e.req.Profile.Spec.Video.X265 = &tc.x265
			r := e.mustConvert()
			if len(r.Warnings) > 0 {
				t.Errorf("warnings: %q", r.Warnings)
			}
			data, err := os.ReadFile(e.out("ep.mkv"))
			if err != nil {
				t.Fatal(err)
			}
			_, used, found := bytes.Cut(data, []byte("x265 (build "))
			if !found {
				t.Fatal("x265 did not write its settings into the video")
			}
			used, _, _ = bytes.Cut(used, []byte{0})
			fields := strings.Fields(string(used))
			for _, want := range strings.Fields(tc.want) {
				if !strings.Contains(" "+strings.Join(fields, " ")+" ", " "+want+" ") {
					t.Errorf("%s is missing in %q", want, used[:min(len(used), 2500)])
				}
			}
		})
	}
}
