package convert

import (
	"errors"
	"math"
	"os/exec"
	"strings"
	"testing"

	"github.com/Toastyice/ffkube/api/v1alpha1"
	"github.com/Toastyice/ffkube/internal/media"
)

// greys has four stripes with these 10-bit values, in the colours of HDR.
const greys = "color=s=320x180:r=24:d=2,format=yuv420p10le,geq=lum='if(lt(X,80),V1,if(lt(X,160),V2,if(lt(X,240),V3,V4)))':cb=512:cr=512,"

func toneMapped(t *testing.T, e *env) *Result {
	t.Helper()
	e.req.Profile.Spec.Video.HDR = v1alpha1.HDRToneMap
	r := e.mustConvert()
	info, err := e.conv.prober().Probe(t.Context(), e.out(r.Output))
	if err != nil {
		t.Fatal(err)
	}
	v := info.OfType("video")[0]
	content, _ := v.LightLevel()
	if v.HDR() != "" || v.Primaries != "bt709" || v.Transfer != "bt709" || v.Matrix != "bt709" || content != 0 || v.MasteringDisplay() != nil {
		t.Errorf("the result is not a normal video: %+v", v)
	}
	return r
}

// Labels alone would also be right if the picture was far too dark. So this looks at the
// brightness that a screen gets, for 5, 100, 203 and 1000 nits in the original.
func TestToneMapBrightness(t *testing.T) {
	t.Parallel()
	const hlgTags = "setparams=color_primaries=bt2020:color_trc=arib-std-b67:colorspace=bt2020nc:range=tv"
	pq := strings.NewReplacer("V1", "281", "V2", "509", "V3", "573", "V4", "723").Replace(greys)
	hlg := strings.NewReplacer("V1", "231", "V2", "616", "V3", "721", "V4", "940").Replace(greys)
	for _, tc := range []struct {
		name, source, data string
		change             func(*v1alpha1.TranscodeProfileSpec)
	}{
		{"HDR10", pq + hdr10Tags, hdr10Data, nil},
		{"HDR10 without data", pq + hdr10Tags, "", nil},
		{"only the curve is named", pq + "setparams=color_trc=smpte2084", "", nil},
		{"HLG", hlg + hlgTags, "", nil},
		{"8 bits", pq + hdr10Tags, hdr10Data, func(s *v1alpha1.TranscodeProfileSpec) { s.Video.PixelFormat = "yuv420p" }},
		{"scaled", pq + hdr10Tags, hdr10Data, func(s *v1alpha1.TranscodeProfileSpec) { s.Video.MaxWidth = 160 }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			e := hdrEnv(t, "film.mkv", hdr10Tags, "")
			must(ffmpeg("-f", "lavfi", "-i", tc.source, "-c:v", "libx265", "-preset", "ultrafast", "-crf", "4", "-x265-params", "log-level=error:pools=1"+tc.data, "-y", e.src()))
			if tc.change != nil {
				tc.change(&e.req.Profile.Spec)
			}
			r := toneMapped(t, e)
			pixels, err := exec.Command("ffmpeg", "-v", "error", "-i", e.out(r.Output), "-frames:v", "1", "-vf", "scale=4:1:flags=area,format=gray10le", "-f", "rawvideo", "-").Output()
			if err != nil || len(pixels) != 8 {
				t.Fatalf("%d bytes, %v", len(pixels), err)
			}
			for i, want := range []float64{21, 72, 85, 100} {
				got := float64(int(pixels[2*i])|int(pixels[2*i+1])<<8) / 10.23 // gray uses the full range
				if math.Abs(got-want) > 2 {
					t.Errorf("stripe %d has %.1f%% brightness, want %.0f%%", i+1, got, want)
				}
			}
		})
	}
}

func TestToneMap(t *testing.T) {
	t.Parallel()
	for name, change := range map[string]func(*v1alpha1.TranscodeProfileSpec){
		"av1":        av1,
		"vp9 in mp4": func(s *v1alpha1.TranscodeProfileSpec) { vp9(s); mp4(s) },
		"prores":     prores,
		// The original has the same codec, but is still HDR.
		"hardly smaller": func(s *v1alpha1.TranscodeProfileSpec) { s.Verify.MinSavingPercent = 99 },
	} {
		for _, file := range []string{"film.mkv", "film.ts"} { // data in the header, and only in frames
			t.Run(name+" from "+file, func(t *testing.T) {
				t.Parallel()
				e := hdrEnv(t, file, hdr10Tags, hdr10Data)
				change(&e.req.Profile.Spec)
				if r := toneMapped(t, e); r.VideoKept {
					t.Error("the HDR video was kept")
				}
			})
		}
	}
	t.Run("HDR10+", func(t *testing.T) {
		t.Parallel()
		e := hdr10PlusEnv(t)
		av1(&e.req.Profile.Spec) // this encoder can store the data of each scene
		toneMapped(t, e)
	})
	t.Run("score", func(t *testing.T) {
		t.Parallel()
		e := hdrEnv(t, "film.mkv", hdr10Tags, hdr10Data)
		withTarget(e, 90, 10, 30)
		e.req.Profile.Spec.Verify.VMAF = &v1alpha1.VMAFSpec{EveryNthFrame: 5}
		if r := toneMapped(t, e); r.CRF == 0 || r.VMAF == nil || r.VMAF.Mean < 85 {
			t.Errorf("crf %d, score %+v, warnings %q", r.CRF, r.VMAF, r.Warnings)
		}
	})
}

func TestBadToneMappingFailsTheConversion(t *testing.T) {
	t.Parallel()
	replace := func(pattern, with string) string {
		return `a=("$@"); for i in "${!a[@]}"; do [ "${a[i]}" = -vf ] && a[i+1]="${a[i+1]` + pattern + `/` + with + `}"; done; exec ffmpeg "${a[@]}"`
	}
	for name, tc := range map[string]struct{ script, want string }{
		"nothing happens":     {replace("/setparams=*", "null"), "still " + media.HDR10},
		"data is left":        {replace("/,sidedata=*", ""), "brightness data"},
		"light level is left": {replace("/,sidedata=delete:type=CONTENT_LIGHT_LEVEL", ""), "brightness data"},
		"screen data is left": {replace("/sidedata=delete:type=MASTERING_DISPLAY_METADATA", "null"), "brightness data"},
		"wrong primaries":     {replace("/format=yuv420p10le", "format=yuv420p10le,setparams=color_primaries=bt2020"), "primaries"},
		"wrong matrix":        {replace("/format=yuv420p10le", "format=yuv420p10le,setparams=colorspace=smpte170m"), "matrix"},
		"wrong curve":         {replace("/format=yuv420p10le", "format=yuv420p10le,setparams=color_trc=linear"), "transfer"},
		"wrong colour range":  {replace("/format=yuv420p10le", "format=yuv420p10le,setparams=range=pc"), "range"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := hdrEnv(t, "film.mkv", hdr10Tags, hdr10Data)
			e.req.Profile.Spec.Video.HDR = v1alpha1.HDRToneMap
			e.fakeFFmpeg(tc.script)
			if _, err := e.convert(); !errors.Is(err, ErrVerify) || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("got %v", err)
			}
			e.untouched()
		})
	}
}
