package convert

import (
	"bytes"
	"encoding/hex"
	"errors"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Toastyice/ffkube/api/v1alpha1"
	"github.com/Toastyice/ffkube/internal/media"
	"github.com/Toastyice/ffkube/internal/plan"
)

const (
	hdr10Tags = "setparams=color_primaries=bt2020:color_trc=smpte2084:colorspace=bt2020nc:range=tv"
	hdr10Data = ":master-display=G(13250,34500)B(7500,3000)R(34000,16000)WP(15635,16450)L(10000000,1):max-cll=1000,400"
	// One HDR10+ message, as it stands before a frame in the video stream.
	hdr10Plus = "4e010431b5003c0001040140000c8007d007d005dc007d240801902803205004b0c806419007d2580962d00af2f80c83180e10000080"
)

// hdrEnv has a short HDR clip as its source, and a profile that keeps HDR10.
// The name's extension decides the container.
func hdrEnv(t *testing.T, name, tags, data string) *env {
	t.Helper()
	e := newEnv(t, animeClip, name, "anime-h265")
	e.req.Profile.Spec.Video.HDR = v1alpha1.HDRKeep
	must(ffmpeg("-f", "lavfi", "-i", "testsrc2=s=320x180:r=24:d=2,format=yuv420p10le,"+tags,
		"-c:v", "libx265", "-preset", "ultrafast", "-crf", "10", "-x265-params", "log-level=error:pools=1"+data, e.src()))
	return e
}

func mp4(s *v1alpha1.TranscodeProfileSpec) { s.Container = v1alpha1.ContainerMP4 }

func TestHDR10IsKept(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, file, data string
		change           func(*v1alpha1.TranscodeProfileSpec)
		display          bool
		content          int
	}{
		{"data in the header", "film.mkv", hdr10Data, nil, true, 1000},
		{"data only in the frames", "film.ts", hdr10Data, nil, true, 1000},
		{"scaled", "film.mkv", hdr10Data, func(s *v1alpha1.TranscodeProfileSpec) { s.Video.MaxWidth = 160 }, true, 1000},
		{"original video kept", "film.mkv", hdr10Data, func(s *v1alpha1.TranscodeProfileSpec) {
			s.Verify.MinSavingPercent = 99
		}, true, 1000},
		{"unknown light level", "film.mkv", strings.Replace(hdr10Data, "1000,400", "0,0", 1), nil, true, 0},
		{"as mp4", "film.mkv", hdr10Data, mp4, true, 1000},
		{"original video kept as mp4", "film.ts", hdr10Data, func(s *v1alpha1.TranscodeProfileSpec) {
			mp4(s)
			s.Verify.MinSavingPercent = 99
		}, true, 1000},
		{"only colour tags", "film.mkv", "", nil, false, 0},
		{"as av1", "film.mkv", hdr10Data, av1, true, 1000},
		{"as av1 from frames", "film.ts", hdr10Data, av1, true, 1000},
		{"as av1 in mp4", "film.mkv", hdr10Data, func(s *v1alpha1.TranscodeProfileSpec) {
			av1(s)
			mp4(s)
		}, true, 1000},
		{"as vp9", "film.mkv", hdr10Data, vp9, true, 1000},
		{"as vp9 from frames", "film.ts", hdr10Data, vp9, true, 1000},
		{"as vp9 in mp4", "film.mkv", hdr10Data, func(s *v1alpha1.TranscodeProfileSpec) {
			vp9(s)
			mp4(s)
		}, true, 1000},
		{"as prores", "film.mkv", hdr10Data, prores, true, 1000},
		{"as prores from frames", "film.ts", hdr10Data, prores, true, 1000},
		{"as prores in mkv", "film.mkv", hdr10Data, func(s *v1alpha1.TranscodeProfileSpec) {
			prores(s)
			toMKV(s)
		}, true, 1000},
		{"as prores without a light level", "film.mkv", strings.Replace(hdr10Data, "1000,400", "0,0", 1), prores, true, 0},
		{"as vp9 in mp4 from frames", "film.ts", hdr10Data, func(s *v1alpha1.TranscodeProfileSpec) {
			vp9(s)
			mp4(s)
		}, true, 1000},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			e := hdrEnv(t, tc.file, hdr10Tags, tc.data)
			if tc.change != nil {
				tc.change(&e.req.Profile.Spec)
			}
			r := e.mustConvert()
			e.published("film." + string(e.req.Profile.Spec.Container))
			info, err := e.conv.prober().Probe(t.Context(), e.out(r.Output))
			if err != nil {
				t.Fatal(err)
			}
			v := info.OfType("video")[0]
			content, _ := v.LightLevel()
			display := v.MasteringDisplay()
			if v.HDR() != media.HDR10 || v.Primaries != "bt2020" || content != tc.content || (display != nil) != tc.display {
				t.Errorf("got %s, %s, light level %d, display %v", v.HDR(), v.Primaries, content, display)
			}
			// AV1 stores these numbers in coarser steps than H.265.
			if display != nil && (math.Abs(display[0]-0.68) > 0.0001 || display[9] != 1000) {
				t.Errorf("display %v", display)
			}
			if r.VideoKept != strings.HasPrefix(tc.name, "original video kept") {
				t.Errorf("video kept: %v", r.VideoKept)
			}
		})
	}
}

func TestLostHDRDataFailsTheConversion(t *testing.T) {
	t.Parallel()
	// Each script encodes well, but damages one kind of HDR data.
	setParams := func(option string) string {
		return `a=("$@"); for i in "${!a[@]}"; do [ "${a[i]}" = -x265-params ] && a[i+1]+=":` + option + `"; done; exec ffmpeg "${a[@]}"`
	}
	filter := func(f string) string { return `exec ffmpeg "${@:1:$#-1}" -vf "` + f + `" "${@: -1}"` }
	for name, script := range map[string]string{
		"brightness curve": filter("setparams=color_trc=bt709"),
		"primaries":        filter("setparams=color_primaries=bt709"),
		"display":          setParams("master-display=G(13250,34500)B(7500,3000)R(30000,16000)WP(15635,16450)L(10000000,1)"),
		"light level":      setParams("max-cll=900,400"),
		"all frame data":   filter("sidedata=delete:type=MASTERING_DISPLAY_METADATA,sidedata=delete:type=CONTENT_LIGHT_LEVEL"),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := hdrEnv(t, "film.mkv", hdr10Tags, hdr10Data)
			e.fakeFFmpeg(script)
			_, err := e.convert()
			if !errors.Is(err, ErrVerify) {
				t.Errorf("got %v, want %v", err, ErrVerify)
			}
			t.Log(err)
			e.untouched()
		})
	}
}

func TestOtherHDRIsRefused(t *testing.T) {
	t.Parallel()
	t.Run("HLG", func(t *testing.T) {
		t.Parallel()
		e := hdrEnv(t, "film.mkv", strings.Replace(hdr10Tags, "smpte2084", "arib-std-b67", 1), "")
		if _, err := e.convert(); !errors.Is(err, plan.ErrUnsupported) {
			t.Error(err)
		}
		e.untouched()
	})
	t.Run("HDR10+", func(t *testing.T) {
		t.Parallel()
		e := hdr10PlusEnv(t)
		_, err := e.convert()
		if !errors.Is(err, plan.ErrUnsupported) || !strings.Contains(err.Error(), "HDR10+") {
			t.Error(err)
		}
		e.untouched()
	})
}

// hdr10PlusEnv has a clip with one HDR10+ message.
func hdr10PlusEnv(t *testing.T) *env {
	t.Helper()
	e := hdrEnv(t, "film.ts", hdr10Tags, hdr10Data+":repeat-headers=1")
	raw := filepath.Join(t.TempDir(), "raw.hevc")
	must(ffmpeg("-i", e.src(), "-c", "copy", raw))
	data, err := os.ReadFile(raw)
	must(err)
	message, err := hex.DecodeString(hdr10Plus)
	must(err)
	start := []byte{0, 0, 0, 1}
	// Before the first message, which belongs to the first frame.
	before, after, found := bytes.Cut(data, append(start, 0x4e, 0x01))
	if !found {
		before, after, found = bytes.Cut(data, []byte{0, 0, 1, 0x4e, 0x01})
	}
	if !found {
		t.Fatal("the clip has no message to put another one next to")
	}
	must(os.WriteFile(raw, bytes.Join([][]byte{before, message, append([]byte{0x4e, 0x01}, after...)}, start), 0o600))
	must(ffmpeg("-i", raw, "-c", "copy", "-bsf:v", "setts=pts=N:dts=N:duration=1:time_base=1/24", "-f", "matroska", e.src()))
	return e
}
