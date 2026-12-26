package convert

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/Toastyice/ffkube/api/v1alpha1"
	"github.com/Toastyice/ffkube/internal/plan"
)

func mov(s *v1alpha1.TranscodeProfileSpec) { s.Container = v1alpha1.ContainerMOV }

// sound is a hash of the decoded audio. A 64-bit fraction can hold every 32-bit
// number exactly, so it is only the same if no bit is lost.
func sound(t *testing.T, path string) string {
	t.Helper()
	sum := filepath.Join(t.TempDir(), "sum")
	must(ffmpeg("-i", path, "-map", "0:a:0", "-c:a", "pcm_f64le", "-f", "md5", sum))
	data, err := os.ReadFile(sum)
	must(err)
	return string(data)
}

func TestMOV(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	srt, chapters := filepath.Join(dir, "s.srt"), filepath.Join(dir, "c.txt")
	must(os.WriteFile(srt, []byte("1\n00:00:00,200 --> 00:00:00,900\nHello\n"), 0o600))
	must(os.WriteFile(chapters, []byte(";FFMETADATA1\n[CHAPTER]\nTIMEBASE=1/1000\nSTART=0\nEND=1000\ntitle=One\n"+
		"[CHAPTER]\nTIMEBASE=1/1000\nSTART=1000\nEND=2000\ntitle=Two\n"), 0o600))
	e := mp4Env(t, "film.mkv", "-i", hevcClip, "-i", srt, "-i", chapters, "-map", "0:v", "-map", "0:a", "-map", "0:a", "-map", "1", "-map_chapters", "2", "-t", "2",
		"-c:v", "libx264", "-preset", "ultrafast", "-c:a:0", "pcm_s24le", "-c:a:1", "ac3", "-c:s", "srt", "-timecode", "01:00:00:00",
		"-metadata:s:a:0", "language=ger", "-metadata:s:a:1", "language=nob", "-metadata:s:s:0", "language=sv")
	mov(&e.req.Profile.Spec)
	e.req.Profile.Spec.Audio.ConvertLossless = nil
	r := e.mustConvert()
	e.published("film.mov")
	out := e.out(r.Output)
	if got := e.streams(out); !strings.HasPrefix(got, "hevc/320x180/yuv420p pcm_s24le/deu ac3/und mov_text/swe") {
		t.Error(got)
	}
	if len(r.Warnings) != 1 || !strings.Contains(r.Warnings[0], `cannot store "nob"`) {
		t.Errorf("warnings %q", r.Warnings)
	}
	if got := probe(t, out, "chapter_tags=title"); got != "One\nTwo" {
		t.Errorf("chapters: %q", got)
	}
	if got := probe(t, out, "stream=codec_tag_string"); !strings.HasPrefix(got, "hvc1") {
		t.Errorf("video tag: %q", got)
	}
	if got := probe(t, out, "format_tags=major_brand"); strings.TrimSpace(got) != "qt" {
		t.Errorf("brand: %q", got)
	}
}

// Every kind of audio that the plan copies into MOV must arrive there unchanged.
func TestMOVAudio(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ encoder, file, want string }{
		{"pcm_s16le", "a.mkv", "pcm_s16le"},
		{"pcm_s16be", "a.mkv", "pcm_s16be"},
		{"pcm_s24le", "a.mkv", "pcm_s24le"},
		{"pcm_s24be", "a.mkv", "pcm_s24be"},
		{"pcm_s32le", "a.mkv", "pcm_s32le"},
		{"pcm_s32be", "a.mkv", "pcm_s32be"},
		{"pcm_f32le", "a.mkv", "pcm_f32le"},
		{"pcm_f32be", "a.mov", "pcm_f32be"},
		{"pcm_f64le", "a.mkv", "pcm_f64le"},
		{"pcm_f64be", "a.mov", "pcm_f64be"},
		{"pcm_u8", "a.mkv", "pcm_u8"},
		{"pcm_s8", "a.mov", "pcm_s8"},
		{"aac", "a.mkv", "aac"},
		{"aac", "a.ts", "aac"},
		{"ac3", "a.mkv", "ac3"},
		{"eac3", "a.mkv", "eac3"},
		{"libmp3lame", "a.mkv", "mp3"},
		{"alac", "a.mkv", "alac"},
		{"flac", "a.mkv", ""},
		{"libopus", "a.mkv", ""},
		{"truehd", "a.mkv", ""},
		{"wmav2", "a.mkv", ""},
		{"dca", "a.mkv", ""},
		{"mp2", "a.ts", ""},
	} {
		t.Run(tc.encoder+" "+tc.file, func(t *testing.T) {
			t.Parallel()
			e := mp4Env(t, tc.file, "-i", hevcClip, "-t", "2", "-ar", "48000", "-ac", "2", "-strict", "-2",
				"-c:v", "libx264", "-preset", "ultrafast", "-c:a", tc.encoder, "-metadata:s:a:0", "language=eng")
			mov(&e.req.Profile.Spec)
			e.req.Profile.Spec.Audio.ConvertLossless = nil
			if tc.want == "" {
				if _, err := e.convert(); !errors.Is(err, plan.ErrUnsupported) {
					t.Errorf("got %v", err)
				}
				e.untouched()
				return
			}
			before := sound(t, e.src())
			r := e.mustConvert()
			e.published("a.mov")
			if got := e.streams(e.out(r.Output)); got != "hevc/320x180/yuv420p "+tc.want+"/eng" || len(r.Warnings) != 0 {
				t.Errorf("%s, warnings %q", got, r.Warnings)
			}
			if after := sound(t, e.out(r.Output)); strings.HasPrefix(tc.want, "pcm_") && after != before {
				t.Error("the sound is not the same")
			}
		})
	}
}

// All languages that MOV can store, one track each. This list is written out here
// and not taken from the plan, so that none can disappear from there unnoticed.
func TestMOVLanguages(t *testing.T) {
	t.Parallel()
	stored := strings.Fields("amh ara asm aym aze bel ben bod bul cat ces cym dan deu dzo ell eng epo est eus fao fas fin fra gle " +
		"grn guj heb hin hrv hun hye ind isl ita jav jpn kan kas kat kaz khm kin kir kor kur lao lat lav lit mal mar mkd mlg mlt mol mon msa mya " +
		"nep nld nor nya ori orm pan pol por pus que ron run rus san sin slk slv smi snd som spa sqi srp swa swe tam tat tel tgk tgl tha tir " +
		"tuk tur uig ukr und urd uzb vie yid zho")
	lost := []string{"nob", "nno", "glg", "xx"}
	args := []string{"-i", hevcClip, "-map", "0:v"}
	for range len(stored) + len(lost) {
		args = append(args, "-map", "0:a")
	}
	args = append(args, "-t", "1", "-c:v", "copy", "-c:a", "aac", "-ar", "8000", "-b:a", "8k")
	for i, l := range append(stored, lost...) {
		args = append(args, "-metadata:s:a:"+strconv.Itoa(i), "language="+l)
	}
	e := mp4Env(t, "a.mkv", args...)
	mov(&e.req.Profile.Spec)
	r := e.mustConvert()
	want := "aac/" + strings.Join(stored, " aac/") + strings.Repeat(" aac/und", len(lost))
	if _, got, _ := strings.Cut(e.streams(e.out(r.Output)), " "); got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
	if len(r.Warnings) != len(lost) {
		t.Errorf("warnings %q", r.Warnings)
	}
}

// Whatever a lossless track has must still be there as PCM.
func TestPCMKeepsEveryBit(t *testing.T) {
	t.Parallel()
	const noise = "anoisesrc=a=0.9:r=48000:seed=1,aformat=channel_layouts=stereo"
	for _, tc := range []struct {
		name, file, source string
		encoder            []string
		want               string
		onlyMKV            bool // MOV can store the source as it is
	}{
		{"flac 16", "a.mkv", noise, []string{"flac", "-sample_fmt", "s16"}, "pcm_s16le", false},
		{"flac 24", "a.mkv", noise, []string{"flac", "-sample_fmt", "s32"}, "pcm_s24le", false},
		{"flac 32", "a.mkv", noise, []string{"flac", "-sample_fmt", "s32", "-bits_per_raw_sample", "32", "-strict", "-2"}, "pcm_s32le", false},
		{"alac 24", "a.mkv", noise, []string{"alac", "-sample_fmt", "s32p"}, "pcm_s24le", false},
		{"truehd", "a.mkv", noise, []string{"truehd", "-sample_fmt", "s32p", "-strict", "-2"}, "pcm_s24le", false},
		{"wavpack 32", "a.mkv", noise, []string{"wavpack", "-sample_fmt", "s32p"}, "pcm_s32le", false},
		{"wavpack float", "a.mkv", noise + ",volume=3", []string{"wavpack", "-sample_fmt", "fltp"}, "pcm_f32le", false}, // louder than 1
		{"float", "a.mov", noise + ",volume=3:precision=float", []string{"pcm_f32be"}, "pcm_f32le", true},
		{"double", "a.mov", noise + ",volume=3:precision=double", []string{"pcm_f64be"}, "pcm_f64le", true},
		{"blu-ray", "a.m2ts", noise, []string{"pcm_bluray", "-sample_fmt", "s32"}, "pcm_s24le", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			e := mp4Env(t, tc.file, append([]string{"-f", "lavfi", "-i", "testsrc2=s=320x180:r=24:d=1", "-f", "lavfi", "-i", tc.source, "-t", "1",
				"-c:v", "libx264", "-preset", "ultrafast", "-metadata:s:a:0", "language=eng", "-c:a"}, tc.encoder...)...)
			e.req.KeepOriginal = true
			e.req.Profile.Spec.Audio = v1alpha1.AudioSpec{WhenNoMatch: v1alpha1.NoMatchKeepAll, ConvertLossless: &v1alpha1.AudioEncodeSpec{Codec: "pcm"}}
			before := sound(t, e.src())
			for _, to := range []v1alpha1.Container{v1alpha1.ContainerMKV, v1alpha1.ContainerMOV} {
				if to == v1alpha1.ContainerMOV && tc.onlyMKV {
					continue
				}
				e.req.Profile.Spec.Container = to
				if filepath.Ext(tc.file) == "."+string(to) {
					e.req.Folders.Output = filepath.Join(filepath.Dir(e.req.Folders.Output), "out-"+string(to))
				}
				r := e.mustConvert()
				if got := e.streams(e.out(r.Output)); got != "hevc/320x180/yuv420p "+tc.want+"/eng" {
					t.Errorf("%s: %s", to, got)
				}
				if len(r.Warnings) != 0 {
					t.Errorf("%s: warnings %q", to, r.Warnings)
				}
				if after := sound(t, e.out(r.Output)); after != before {
					t.Errorf("%s: the sound is not the same", to)
				}
			}
		})
	}
}

// ffmpeg's FLAC encoder cuts these to 24 bits, with a message that is on the list of
// harmless ones.
func TestFLACDoesNotCutBits(t *testing.T) {
	t.Parallel()
	for _, encoder := range []string{"pcm_s32le", "pcm_f32le", "pcm_f64le", "pcm_s24le"} {
		t.Run(encoder, func(t *testing.T) {
			t.Parallel()
			e := audioEnv(t, "anoisesrc=a=0.9:r=48000:seed=1,aformat=channel_layouts=stereo", encoder, lossless("flac", "", 0))
			want, warnings := encoder, 1
			if encoder == "pcm_s24le" {
				want, warnings = "flac", 0
			}
			before := sound(t, e.src())
			e.req.KeepOriginal = true
			r := e.mustConvert()
			if after := sound(t, e.out(r.Output)); after != before {
				t.Error("the sound is not the same")
			}
			if got := e.streams(e.out(r.Output)); !strings.HasSuffix(got, " "+want+"/eng") || len(r.Warnings) != warnings {
				t.Errorf("%s, warnings %q", got, r.Warnings)
			}
			if want == "flac" {
				return
			}
			mp4(&e.req.Profile.Spec)
			if _, err := e.convert(); !errors.Is(err, plan.ErrUnsupported) {
				t.Errorf("mp4: got %v", err)
			}
		})
	}
}
