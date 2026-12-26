package convert

import (
	"errors"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Toastyice/ffkube/api/v1alpha1"
	"github.com/Toastyice/ffkube/internal/media"
	"github.com/Toastyice/ffkube/internal/plan"
)

// prores changes a profile to ProRes in MOV.
func prores(s *v1alpha1.TranscodeProfileSpec) {
	mov(s)
	s.Video = v1alpha1.VideoSpec{ProRes: &v1alpha1.ProResSpec{Profile: v1alpha1.ProResStandard},
		HDR: s.Video.HDR, Interlaced: v1alpha1.InterlacedIgnore}
	s.Verify.MinSavingPercent = 0
	s.Audio = v1alpha1.AudioSpec{ConvertLossless: &v1alpha1.AudioEncodeSpec{Codec: "pcm"}}
}

func toMKV(s *v1alpha1.TranscodeProfileSpec) { s.Container = v1alpha1.ContainerMKV }

// proresEnv has a source that ffmpeg makes from these arguments.
func proresEnv(t *testing.T, name string, args ...string) *env {
	t.Helper()
	e := newEnv(t, animeClip, name, "gameplay-h265")
	prores(&e.req.Profile.Spec)
	must(ffmpeg(append(args, e.src())...))
	return e
}

func generated(source, codec string, more ...string) []string {
	return append([]string{"-f", "lavfi", "-i", source, "-c:v", codec}, more...)
}

func TestProResConverts(t *testing.T) {
	t.Parallel()
	const pattern = "testsrc2=s=640x360:r=24:d=2"
	for _, tc := range []struct {
		name, source, pixels, want string
		change                     func(*v1alpha1.TranscodeProfileSpec)
	}{
		{"mov", pattern, "yuv420p", "prores/640x360/yuv422p10le", nil},
		{"mkv", pattern, "yuv420p", "prores/640x360/yuv422p10le", toMKV},
		{"Proxy", pattern, "yuv420p", "prores/640x360/yuv422p10le", func(s *v1alpha1.TranscodeProfileSpec) { s.Video.ProRes.Profile = v1alpha1.ProResProxy }},
		{"LT", pattern, "yuv420p", "prores/640x360/yuv422p10le", func(s *v1alpha1.TranscodeProfileSpec) { s.Video.ProRes.Profile = v1alpha1.ProResLT }},
		{"HQ", pattern, "yuv420p", "prores/640x360/yuv422p10le", func(s *v1alpha1.TranscodeProfileSpec) { s.Video.ProRes.Profile = v1alpha1.ProResHQ }},
		{"scaled", pattern, "yuv420p", "prores/320x180/yuv422p10le", func(s *v1alpha1.TranscodeProfileSpec) { s.Video.MaxWidth = 320 }},
		{"odd size", "testsrc2=s=321x181:r=24:d=2", "yuv444p", "prores/320x180/yuv422p10le", nil},
		{"full colour range", pattern + ",scale=out_range=pc", "yuvj420p", "prores/640x360/yuv422p10le", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			e := proresEnv(t, "c.mkv", generated(tc.source, "libx264", "-pix_fmt", tc.pixels, "-preset", "ultrafast", "-crf", "10")...)
			e.req.Profile.Spec.Verify.VMAF = &v1alpha1.VMAFSpec{EveryNthFrame: 5}
			if tc.change != nil {
				tc.change(&e.req.Profile.Spec)
			}
			r := e.mustConvert()
			e.published("c." + string(e.req.Profile.Spec.Container))
			if got := e.streams(e.out(r.Output)); got != tc.want {
				t.Errorf("got %s, want %s", got, tc.want)
			}
			name := string(e.req.Profile.Spec.Video.ProRes.Profile)
			tag := map[string]string{"Proxy": "apco", "LT": "apcs", "Standard": "apcn", "HQ": "apch"}[name]
			if got := probe(t, e.out(r.Output), "stream=profile,codec_tag_string"); got != name+"|"+tag {
				t.Errorf("profile and tag: %s, want %s", got, tag)
			}
			if r.VMAF == nil || r.VMAF.Mean < 90 || len(r.Warnings) != 1 || !strings.Contains(r.Warnings[0], "no audio") {
				t.Errorf("score %+v, warnings %q", r.VMAF, r.Warnings)
			}
			data, err := os.ReadFile(e.out(r.Output))
			must(err)
			if !strings.Contains(string(data), "apl0") {
				t.Error("the name of the encoder is not Apple's")
			}
		})
	}
}

// shown is the colour in the middle of the first picture, as red, green and blue, for
// a player that uses this matrix.
func shown(t *testing.T, path, matrix string) []byte {
	t.Helper()
	out, err := exec.Command("ffmpeg", "-v", "error", "-i", path, "-map", "0:v", "-frames:v", "1",
		"-vf", "scale=in_color_matrix="+matrix+",format=rgb24,crop=1:1:64:64", "-f", "rawvideo", "-").Output()
	must(err)
	return out
}

// The same colour must come out, whatever the form of the source.
func TestProResColours(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, matrix, space, scaleRange, label, pixels, codec, file string
	}{
		{"HD", "bt709", "bt709", "tv", "tv", "yuv420p", "ffv1", "c.mkv"},
		{"PAL", "bt601", "bt470bg", "tv", "tv", "yuv420p", "ffv1", "c.mkv"},
		{"NTSC", "bt601", "smpte170m", "tv", "tv", "yuv420p", "ffv1", "c.mkv"},
		{"wide colours", "bt2020nc", "bt2020nc", "tv", "tv", "yuv420p10le", "ffv1", "c.mkv"},
		{"full range", "bt709", "bt709", "pc", "pc", "yuv420p", "ffv1", "c.mkv"},
		{"full range of SD", "bt601", "smpte170m", "pc", "pc", "yuv420p", "ffv1", "c.mkv"},
		{"full range, 10 bits", "bt709", "bt709", "pc", "pc", "yuv420p10le", "ffv1", "c.mkv"},
		{"full range from a phone", "bt709", "bt709", "pc", "pc", "yuvj420p", "libx264", "c.mp4"},
		// Without labels the numbers stay, so every program still guesses the same.
		{"no labels, HD", "bt709", "unknown", "tv", "unknown", "yuv420p", "ffv1", "c.mkv"},
		{"no labels, SD", "bt601", "unknown", "tv", "unknown", "yuv420p", "ffv1", "c.mkv"},
		{"4:2:2", "bt709", "bt709", "tv", "tv", "yuv422p", "ffv1", "c.mkv"},
		{"4:4:4, 12 bits", "bt709", "bt709", "tv", "tv", "yuv444p12le", "ffv1", "c.mkv"},
		{"4:1:1", "bt601", "smpte170m", "tv", "tv", "yuv411p", "ffv1", "c.mkv"},
		{"4:1:0", "bt601", "smpte170m", "tv", "tv", "yuv410p", "ffv1", "c.mkv"},
		{"4:4:0", "bt709", "bt709", "tv", "tv", "yuv440p", "ffv1", "c.mkv"},
		{"capture card", "bt709", "bt709", "tv", "tv", "uyvy422", "rawvideo", "c.mov"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			e := proresEnv(t, tc.file, generated("color=0xC83C1E:s=128x128:r=24:d=1,format=gbrp,scale=out_color_matrix="+tc.matrix+":out_range="+tc.scaleRange+
				",format="+tc.pixels+",setparams=range="+tc.label+":colorspace="+tc.space, tc.codec)...)
			before, err := e.conv.prober().Probe(t.Context(), e.src())
			must(err)
			if got := before.Streams[0]; got.PixelFormat != tc.pixels {
				t.Fatalf("the source is %+v", got)
			}
			r := e.mustConvert()
			got := shown(t, e.out(r.Output), tc.matrix)
			for i, want := range []byte{200, 60, 30} {
				if math.Abs(float64(got[i])-float64(want)) > 5 {
					t.Errorf("the colour is %v, want [200 60 30]", got)
					break
				}
			}
			after, err := e.conv.prober().Probe(t.Context(), e.out(r.Output))
			must(err)
			if a, b := before.Streams[0], after.Streams[0]; b.Range != "tv" || a.Matrix != b.Matrix {
				t.Errorf("range %q, matrix from %q to %q", b.Range, a.Matrix, b.Matrix)
			}
		})
	}
}

func TestProResRefuses(t *testing.T) {
	t.Parallel()
	const pattern = "testsrc2=s=320x180:r=24:d=1"
	for name, args := range map[string][]string{
		"rgb":                  generated(pattern, "ffv1", "-pix_fmt", "gbrp"),
		"alpha":                generated(pattern, "ffv1", "-pix_fmt", "yuva420p"),
		"alpha in ProRes 4444": generated(pattern, "prores_ks", "-pix_fmt", "yuva444p10le"),
		"only brightness":      generated(pattern, "ffv1", "-pix_fmt", "gray"),
		"colour matrix":        generated(pattern+",format=yuv420p,setparams=colorspace=ycgco", "ffv1"),
		"marked as interlaced": generated("testsrc2=s=720x576:r=50:d=1,interlace=scan=tff", "libx264", "-flags", "+ilme+ildct"),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := proresEnv(t, "c.mkv", args...)
			if _, err := e.convert(); !errors.Is(err, plan.ErrUnsupported) {
				t.Errorf("got %v", err)
			}
			e.untouched()
			if p, err := e.conv.Preview(t.Context(), e.req); err != nil || p.Action != PreviewRefuse {
				t.Errorf("preview %+v, %v", p, err)
			}
		})
	}
}

func TestProResInterlaced(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, source string
		output       v1alpha1.DeinterlaceOutput
		interlaced   bool
		frames       int64
	}{
		{"tv", "testsrc2=s=720x576:r=50:d=4,interlace=scan=tff", v1alpha1.DeinterlaceSameRate, true, 100},
		{"tv, double rate", "testsrc2=s=720x576:r=50:d=4,interlace=scan=tff", v1alpha1.DeinterlaceDoubleRate, true, 200},
		{"film with a wrong label", "testsrc2=s=720x576:r=25:d=4,setfield=tff", v1alpha1.DeinterlaceSameRate, false, 100},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			e := proresEnv(t, "tv.mkv", generated(tc.source, "libx264", "-preset", "ultrafast", "-crf", "10", "-flags", "+ilme+ildct")...)
			v := &e.req.Profile.Spec.Video
			if tc.interlaced {
				v.Interlaced = v1alpha1.InterlacedRefuse
				if _, err := e.convert(); !errors.Is(err, plan.ErrUnsupported) {
					t.Errorf("Refuse: got %v", err)
				}
				e.untouched()
			}
			v.Interlaced = v1alpha1.InterlacedDeinterlace
			v.Deinterlace = &v1alpha1.DeinterlaceSpec{Filter: v1alpha1.DeinterlaceBwdif, Output: tc.output}
			e.req.Profile.Spec.Verify.VMAF = &v1alpha1.VMAFSpec{EveryNthFrame: 5}
			r := e.mustConvert()
			info, err := e.conv.prober().Probe(t.Context(), e.out(r.Output))
			must(err)
			if info.Streams[0].LabelledInterlaced() || r.Frames != tc.frames || r.VMAF == nil || r.VMAF.Mean < 80 {
				t.Errorf("label %q, %+v, score %+v", info.Streams[0].FieldOrder, r, r.VMAF)
			}
		})
	}
}

func TestProResMinSaving(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		to   v1alpha1.ProResProfile
		kept bool
	}{{"the same again", v1alpha1.ProResStandard, true}, {"much smaller", v1alpha1.ProResProxy, false}} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			e := proresEnv(t, "c.mov", generated("testsrc2=s=640x360:r=24:d=2", "prores_ks", "-profile:v", "2")...)
			e.req.Profile.Spec.Video.ProRes.Profile = tc.to
			e.req.Profile.Spec.Verify.MinSavingPercent = 20
			if r := e.mustConvert(); r.VideoKept != tc.kept || !strings.HasPrefix(e.streams(e.out(r.Output)), "prores/640x360") {
				t.Errorf("%+v", r)
			}
			e.published("c.mov")
		})
	}
}

// counted makes ffmpeg leave a file when it starts to encode.
func (e *env) counted() (started func() bool) {
	mark := filepath.Join(e.TempDir(), "started")
	e.fakeFFmpeg(`touch "` + mark + `"; exec ffmpeg "$@"`)
	return func() bool { _, err := os.Stat(mark); return err == nil }
}

func TestProResSize(t *testing.T) {
	t.Parallel()
	const sound = "anoisesrc=r=48000:d=2"
	for _, tc := range []struct{ name, source string }{
		{"black", "color=black:s=640x360:r=24:d=2"},
		{"noise", "color=gray:s=640x360:r=12:d=2,format=yuv422p,noise=alls=100:allf=t+u"},
		{"noise with a size that fills no slice", "color=gray:s=350x190:r=12:d=2,format=yuv422p,noise=alls=100:allf=t+u"},
		{"noise in SD", "color=gray:s=1008x576:r=4:d=2,format=yuv422p,noise=alls=100:allf=t+u"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			for _, profile := range []v1alpha1.ProResProfile{v1alpha1.ProResProxy, v1alpha1.ProResHQ} {
				e := proresEnv(t, "c.mkv", "-f", "lavfi", "-i", tc.source, "-f", "lavfi", "-i", sound, "-map", "0", "-map", "1", "-map", "1",
					"-c:v", "libx264", "-preset", "ultrafast", "-crf", "5", "-c:a:0", "flac", "-c:a:1", "ac3")
				e.req.KeepOriginal = true
				e.req.Profile.Spec.Video.ProRes.Profile = profile
				size := e.mustConvert().OutputBytes
				reset := func() {
					must(os.RemoveAll(e.req.Folders.Output))
					must(os.RemoveAll(e.req.Folders.Staging))
				}
				reset()
				info, pl, err := e.conv.Plan(t.Context(), e.src(), e.req.Profile)
				must(err)
				tracks, err := e.conv.prober().ScanPackets(t.Context(), e.src())
				must(err)
				least, most := pl.ProResSize(profile, tracks)
				guess, _ := pl.ProResSize(profile, plan.HeaderTracks(info))
				t.Logf("%s: %d is between %d and %d", profile, size, least, most)
				if least > size || most < size || guess <= 0 {
					t.Errorf("%s: %d is not between %d and %d", profile, size, least, most)
				}
				if tc.name == "black" && size > least*2 || tc.name == "noise" && float64(most-1<<20) > 1.3*float64(size) {
					t.Errorf("%s: %d is far from %d or %d", profile, size, least, most)
				}

				// It can never fit, so nothing is encoded.
				started := e.counted()
				e.conv.ScratchLimit = least - 1
				_, err = e.convert()
				if !errors.Is(err, ErrTooLarge) || !Permanent(err) || started() {
					t.Errorf("%s: got %v, encoded: %v", profile, err, started())
				} else if m := err.Error(); !strings.Contains(m, "resources.scratch") || !strings.Contains(m, "1Gi would be enough") {
					t.Errorf("%s: %s", profile, m)
				}
				e.untouched()

				// It might fit, and the encoding shows that it does not.
				if size/2 > least {
					e.conv.ScratchLimit = size / 2
					_, err = e.convert()
					if !errors.Is(err, ErrTooLarge) || !started() || !strings.Contains(err.Error(), "1Gi would be enough") {
						t.Errorf("%s: got %v, encoded: %v", profile, err, started())
					}
					e.untouched()
				}

				// It might not fit, but does.
				e.conv.ScratchLimit = size + size/50
				p, err := e.conv.Preview(t.Context(), e.req)
				must(err)
				if warned := strings.Contains(strings.Join(p.Warnings, " "), "resources.scratch"); warned != (most > e.conv.ScratchLimit) {
					t.Errorf("%s: preview %q", profile, p.Warnings)
				}
				if r := e.mustConvert(); strings.Contains(strings.Join(r.Warnings, " "), "scratch") {
					t.Errorf("%s: a warning that is no longer true: %q", profile, r.Warnings)
				}
				reset()
			}
		})
	}
}

func TestEnoughScratch(t *testing.T) {
	for bytes, want := range map[int64]string{1: "1Gi ", 1 << 30: "2Gi ", 19 << 30: "20Gi ", 19<<30 + 1: "21Gi ", 190 << 30: "200Gi "} {
		if got := enough(bytes); !strings.HasPrefix(got, want) {
			t.Errorf("%d: got %q, want %s", bytes, got, want)
		}
	}
}

func TestProResLostColours(t *testing.T) {
	source := media.Stream{Primaries: "bt709", Transfer: "bt709", Matrix: "bt709"}
	want := plan.Output{Source: source, Encoder: "prores_ks", Codec: "prores"}
	if err := checkProResColours(want, source); err != nil {
		t.Error(err)
	}
	for name, change := range map[string]func(*media.Stream){
		"primaries": func(s *media.Stream) { s.Primaries = "" },
		"transfer":  func(s *media.Stream) { s.Transfer = "" },
		"matrix":    func(s *media.Stream) { s.Matrix = "smpte170m" },
	} {
		have := source
		change(&have)
		if checkProResColours(want, have) == nil {
			t.Errorf("%s: no error", name)
		}
		// What the source does not say cannot get lost.
		if err := checkProResColours(plan.Output{Encoder: "prores_ks", Codec: "prores"}, have); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	// An encoder that forgets the labels, from start to end.
	e := proresEnv(t, "c.mkv", generated("testsrc2=s=320x180:r=24:d=1,format=yuv420p,setparams=range=tv:colorspace=bt709:color_primaries=bt709:color_trc=bt709", "libx264")...)
	e.fakeFFmpeg(`o="${@: -1}"; exec ffmpeg "${@:1:$#-3}" -vf setparams=colorspace=unknown:color_primaries=unknown:color_trc=unknown -f mov "$o"`)
	if _, err := e.convert(); !errors.Is(err, ErrVerify) || !strings.Contains(err.Error(), "colour") {
		t.Errorf("got %v", err)
	}
	e.untouched()
}
