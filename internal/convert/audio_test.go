package convert

import (
	"errors"
	"fmt"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/Toastyice/ffkube/api/v1alpha1"
)

// audioEnv has a file with one audio track, made by an ffmpeg source filter.
func audioEnv(t *testing.T, source, encoder string, spec v1alpha1.AudioSpec) *env {
	t.Helper()
	e := newEnv(t, animeClip, "a.mkv", "gameplay-h265")
	must(ffmpeg("-f", "lavfi", "-i", "testsrc2=s=320x180:r=24:d=2", "-f", "lavfi", "-i", source, "-t", "2",
		"-c:v", "libx264", "-preset", "ultrafast", "-strict", "-2", "-c:a", encoder, "-metadata:s:a:0", "language=eng", e.src()))
	spec.WhenNoMatch = v1alpha1.NoMatchKeepAll
	e.req.Profile.Spec.Audio = spec
	return e
}

func lossless(codec, bitrate string, maxChannels int32) v1alpha1.AudioSpec {
	return v1alpha1.AudioSpec{ConvertLossless: &v1alpha1.AudioEncodeSpec{Codec: codec, Bitrate: bitrate, MaxChannels: maxChannels}}
}

func lossy(from v1alpha1.LossyAudioCodec, codec, bitrate string, maxChannels int32) v1alpha1.AudioSpec {
	return v1alpha1.AudioSpec{ConvertLossy: &v1alpha1.AudioLossySpec{From: []v1alpha1.LossyAudioCodec{from},
		AudioEncodeSpec: v1alpha1.AudioEncodeSpec{Codec: codec, Bitrate: bitrate, MaxChannels: maxChannels}}}
}

func TestAudioIsConverted(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, layout, encoder string
		audio                 v1alpha1.AudioSpec
		want                  string // codec, channels
	}{
		{"truehd to opus", "5.1(side)", "truehd", lossless("opus", "256k", 0), "opus|6|5.1"},
		{"dts to opus", "5.1(side)", "dca", lossy("dts", "opus", "256k", 0), "opus|6|5.1"},
		{"dts with 5 channels", "5.0(side)", "dca", lossy("dts", "opus", "256k", 0), "opus|5|5.0"},
		{"quadro", "quad(side)", "flac", lossless("opus", "256k", 0), "opus|4|quad"},
		{"2.1", "2.1", "aac", lossy("aac", "opus", "256k", 0), "opus|6|5.1"},
		{"4.0", "4.0", "aac", lossy("aac", "opus", "256k", 0), "opus|6|5.1"},
		{"wide", "7.1(wide)", "aac", lossy("aac", "opus", "256k", 0), "opus|8|7.1"},
		{"rear centre", "6.1(back)", "aac", lossy("aac", "opus", "256k", 0), "opus|8|7.1"},
		{"no layout", "7.1", "pcm_s24le", lossless("opus", "256k", 0), "opus|8|7.1"},
		{"mono with too much", "mono", "flac", lossless("opus", "900k", 0), "opus|1|mono"},
		{"mono with too much aac", "mono", "flac", lossless("aac", "900k", 0), "aac|1|mono"},
		{"stereo with too much ac3", "stereo", "flac", lossless("ac3", "900k", 0), "ac3|2|stereo"},
		{"stereo with too much eac3", "stereo", "flac", lossless("eac3", "9000k", 0), "eac3|2|stereo"},
		{"7.1 to ac3", "7.1", "flac", lossless("ac3", "640k", 0), "ac3|6|5.1(side)"},
		{"7.1 to eac3", "7.1", "flac", lossless("eac3", "640k", 0), "eac3|6|5.1(side)"},
		{"7.1 to 5.1", "7.1", "flac", lossless("aac", "320k", 6), "aac|6|5.1"},
		{"5.1 to stereo", "5.1(side)", "truehd", lossless("opus", "128k", 2), "opus|2|stereo"},
		{"same codec to stereo", "5.1", "aac", lossy("aac", "aac", "160k", 2), "aac|2|stereo"},
		{"truehd to flac", "5.1(side)", "truehd", lossless("flac", "", 0), "flac|6|5.1(side)"},
		{"6 channels without bass to ac3", "6.0", "aac", lossy("aac", "ac3", "448k", 0), "ac3|6|5.1(side)"},
		{"6 front channels to eac3", "6.0(front)", "aac", lossy("aac", "eac3", "448k", 0), "eac3|6|5.1(side)"},
		{"pcm to flac", "stereo", "pcm_s16le", lossless("flac", "", 0), "flac|2|stereo"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			e := audioEnv(t, "anoisesrc=a=0.1:r=48000,aformat=channel_layouts="+tc.layout, tc.encoder, tc.audio)
			for _, change := range []func(*v1alpha1.TranscodeProfileSpec){nil, mp4} {
				e.req.KeepOriginal = true
				if change != nil {
					change(&e.req.Profile.Spec)
				}
				r := e.mustConvert()
				if got := probe(t, e.out(r.Output), "stream=codec_name,channels,channel_layout"); !strings.HasSuffix(got, "\n"+tc.want) {
					t.Errorf("%s: got %q, want %s", r.Output, got, tc.want)
				}
				guess := tc.name == "no layout" && len(r.Warnings) == 1 && strings.Contains(r.Warnings[0], "Guessed")
				if len(r.Warnings) != 0 && !guess {
					t.Errorf("warnings %q", r.Warnings)
				}
			}
		})
	}
}

var peak = regexp.MustCompile(`Peak level dB: (\S+)`)

// peaks returns how loud each channel is, in dB. More than 0 is distorted.
func peaks(t *testing.T, path string) []float64 {
	t.Helper()
	text, err := exec.Command("ffmpeg", "-hide_banner", "-i", path, "-af", "atrim=0.5:1.5,astats=measure_overall=none", "-f", "null", "-").CombinedOutput()
	must(err)
	var out []float64
	for _, m := range peak.FindAllStringSubmatch(string(text), -1) {
		v, err := strconv.ParseFloat(m[1], 64)
		must(err)
		out = append(out, v)
	}
	return out
}

// All channels are loud at the same time.
func TestDownmixIsNotDistorted(t *testing.T) {
	t.Parallel()
	const loud = "0.9*sin(1000*t)"
	source := "aevalsrc=" + strings.Repeat(loud+"|", 5) + loud + ":c=5.1(side):s=48000"
	for _, codec := range []string{"opus", "aac"} {
		for _, encoder := range []string{"dca", "truehd"} { // decoded to different number formats
			audio := lossless(codec, "256k", 2)
			if encoder == "dca" {
				audio = lossy("dts", codec, "256k", 2)
			}
			e := audioEnv(t, source, encoder, audio)
			for i, p := range peaks(t, e.out(e.mustConvert().Output)) {
				if p > 0.2 || p < -4 {
					t.Errorf("%s to %s: channel %d has %.1f dB", encoder, codec, i, p)
				}
			}
		}
	}
}

// Each speaker gets another volume, so that a mix-up shows.
func TestOpusKeepsTheSpeakers(t *testing.T) {
	t.Parallel()
	var channels []string
	for i := range 6 {
		channels = append(channels, fmt.Sprintf("0.8*%f*sin(500*t)", 1/float64(int(1)<<i))) // 6 dB less each time
	}
	e := audioEnv(t, "aevalsrc="+strings.Join(channels, "|")+":c=5.1(side):s=48000", "truehd", lossless("opus", "512k", 0))
	got := peaks(t, e.out(e.mustConvert().Output))
	if len(got) != 6 {
		t.Fatalf("got %v", got)
	}
	for i, p := range got {
		if want := -1.9 - 6.02*float64(i); p < want-1.5 || p > want+1.5 {
			t.Errorf("speaker %d has %.1f dB, want %.1f", i, p, want)
		}
	}
}

func TestLostChannelsFailTheConversion(t *testing.T) {
	t.Parallel()
	e := audioEnv(t, "anoisesrc=a=0.1:r=48000,aformat=channel_layouts=5.1", "flac", lossless("aac", "256k", 0))
	e.fakeFFmpeg(`exec ffmpeg "${@:1:$#-1}" -ac:1 2 "${@: -1}"`)
	if _, err := e.convert(); !errors.Is(err, ErrVerify) {
		t.Errorf("got %v, want %v", err, ErrVerify)
	}
	e.untouched()
}

func TestStereoIsAdded(t *testing.T) {
	t.Parallel()
	for _, container := range []v1alpha1.Container{v1alpha1.ContainerMKV, v1alpha1.ContainerMP4} {
		for _, keptVideo := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, video kept %v", container, keptVideo), func(t *testing.T) {
				t.Parallel()
				e := newEnv(t, animeClip, "a.mkv", "gameplay-h265")
				must(ffmpeg("-i", hevcClip, "-f", "lavfi", "-i", "anoisesrc=a=0.1:r=48000,aformat=channel_layouts=5.1(side)", "-t", "2",
					"-map", "0:v", "-map", "1", "-map", "1", "-c:v", "copy", "-strict", "-2", "-c:a:0", "dca", "-c:a:1", "ac3", "-ac:a:1", "2",
					"-metadata:s:a:0", "language=eng", "-metadata:s:a:0", "title=DTS 5.1", "-disposition:a:0", "default",
					"-metadata:s:a:1", "language=ger", "-disposition:a:1", "0", e.src()))
				spec := &e.req.Profile.Spec
				spec.Container = container
				spec.Audio = v1alpha1.AudioSpec{WhenNoMatch: v1alpha1.NoMatchKeepAll, AddStereo: &v1alpha1.AudioStereoSpec{Codec: "aac", Bitrate: "160k"}}
				spec.Verify.MinSavingPercent = 0
				if keptVideo {
					spec.Verify.MinSavingPercent = 99
				}
				r := e.mustConvert()
				e.published(r.Output)
				out := e.out(r.Output)
				if got := e.streams(out); r.VideoKept != keptVideo || !strings.HasSuffix(got, " dts/eng aac/eng ac3/deu") {
					t.Errorf("video kept %v, %s", r.VideoKept, got)
				}
				if got := strings.Fields(probe(t, out, "stream=channels:stream_disposition=default")); strings.Join(got[1:], " ") != "6|1 2|0 2|0" {
					t.Errorf("channels and default: %q", got)
				}
				titles := probe(t, out, "stream_tags=title,name")
				if !strings.Contains(titles, "DTS 5.1") || !strings.Contains(titles, "Stereo") || strings.Count(titles, "DTS") != 1 {
					t.Errorf("titles %q", titles)
				}
				if !keptVideo && len(r.Warnings) != 0 {
					t.Errorf("warnings %q", r.Warnings)
				}
			})
		}
	}
}
