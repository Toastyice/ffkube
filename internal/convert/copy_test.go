package convert

import (
	"bytes"
	"encoding/binary"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Toastyice/ffkube/api/v1alpha1"
	"github.com/Toastyice/ffkube/internal/media"
	"github.com/Toastyice/ffkube/internal/plan"
)

// copyEnv makes a clip and a profile that copies its video.
func copyEnv(t *testing.T, name string, to v1alpha1.Container, args ...string) *env {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	must(ffmpeg(append(args, path)...))
	return copyOfFile(t, path, to)
}

func copyOfFile(t *testing.T, path string, to v1alpha1.Container) *env {
	t.Helper()
	e := newEnv(t, path, filepath.Base(path), "gameplay-h265")
	e.req.Profile.Spec = v1alpha1.TranscodeProfileSpec{Container: to, Video: v1alpha1.VideoSpec{Copy: &v1alpha1.CopySpec{}},
		Attachments: v1alpha1.AttachmentsKeep, Verify: e.req.Profile.Spec.Verify}
	e.req.Profile.Spec.Verify.MinSavingPercent = 0
	return e
}

const lavfi, small = "-f lavfi -i ", "testsrc2=s=320x240:r=25:d=2"

func clip(args string) []string { return strings.Fields(lavfi + small + " " + args) }

// pictures is a checksum of every decoded frame.
func pictures(t *testing.T, path string) string {
	t.Helper()
	out, err := exec.Command("ffmpeg", "-v", "error", "-threads", "2", "-i", path, "-map", "0:v:0", "-fps_mode", "passthrough", "-f", "md5", "-").Output()
	must(err)
	return string(out)
}

func (e *env) refused(want error, text string) {
	e.Helper()
	_, err := e.convert()
	if !errors.Is(err, want) || !Permanent(err) || !strings.Contains(err.Error(), text) {
		e.Errorf("got %v, want %q", err, text)
	}
	e.untouched()
}

// Every codec that the plan allows, into every container. The others must be refused.
// Missing is VC-1, which ffmpeg cannot make.
func TestCopyCodecs(t *testing.T) {
	t.Parallel()
	const all, mkv, noMP4 = "mkv mp4 mov", "mkv", "mkv mov"
	for _, tc := range []struct{ name, file, args, allowed string }{
		{"h264", "a.ts", "-c:v libx264 -preset fast -bf 2", all},
		{"hevc", "a.ts", "-c:v libx265 -preset fast -x265-params log-level=error", all},
		{"mpeg2", "a.ts", "-c:v mpeg2video -bf 2", all},
		{"mpeg4", "a.avi", "-c:v mpeg4", all},
		{"av1", "a.webm", "-c:v libsvtav1 -preset 12", "mkv mp4"},
		{"vp9", "a.webm", "-c:v libvpx-vp9 -cpu-used 8 -b:v 200k", "mkv mp4"},
		{"vp8", "a.webm", "-c:v libvpx -cpu-used 8 -b:v 200k", mkv},
		{"prores", "a.mov", "-c:v prores_ks -profile:v 2", noMP4},
		{"dnxhd", "a.mov", "-c:v dnxhd -profile:v dnxhr_lb -pix_fmt yuv422p", noMP4},
		{"mjpeg", "a.avi", "-c:v mjpeg -pix_fmt yuvj420p", noMP4},
		{"ffv1", "a.avi", "-c:v ffv1", mkv},
		{"theora", "a.ogv", "-c:v libtheora", mkv},
		{"wmv1", "a.wmv", "-c:v wmv1", mkv},
		{"wmv2", "a.wmv", "-c:v wmv2", mkv},
		{"msmpeg4", "a.avi", "-c:v msmpeg4", mkv},
		{"flv1", "a.flv", "-c:v flv1", mkv},
		{"rawvideo", "a.avi", "-c:v rawvideo -pix_fmt yuv420p -t 0.2", ""},
	} {
		source := filepath.Join(t.TempDir(), tc.file)
		must(ffmpeg(append(clip(tc.args), source)...))
		want := pictures(t, source)
		for _, to := range []string{"mkv", "mp4", "mov"} {
			t.Run(tc.name+" to "+to, func(t *testing.T) {
				e := copyOfFile(t, source, v1alpha1.Container(to))
				if to == "mov" && tc.file == "a.mov" { // else there is nothing to do
					e.req.Source = "b.x"
					must(os.Rename(filepath.Join(e.req.Folders.Input, tc.file), e.src()))
				}
				if !strings.Contains(tc.allowed, to) {
					e.refused(plan.ErrUnsupported, "cannot store")
					return
				}
				r := e.mustConvert()
				e.published(r.Output)
				if got := pictures(t, e.out(r.Output)); got != want {
					t.Error("other pictures")
				}
				if len(r.Warnings) != 1 || r.Frames != 0 || filepath.Ext(r.Output) != "."+to { // no audio
					t.Errorf("%+v", r)
				}
			})
		}
	}
}

// Everything around the video, with a recording that starts in the middle of a scene.
func TestCopyWholeFile(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	full, cut := filepath.Join(dir, "full.ts"), filepath.Join(dir, "tv.ts")
	must(ffmpeg("-f", "lavfi", "-i", "testsrc2=s=320x240:r=25:d=3,setsar=16/11,setfield=tff", "-f", "lavfi", "-i", "sine=d=3", "-map", "0", "-map", "1", "-map", "1",
		"-c:v", "libx264", "-x264-params", "tff=1", "-g", "50", "-bf", "2", "-c:a:0", "ac3", "-c:a:1", "mp2",
		"-metadata:s:a:0", "language=ger", "-metadata:s:a:1", "language=eng", full))
	data, err := os.ReadFile(full)
	must(err)
	must(os.WriteFile(cut, data[188*60:], 0o600))
	for _, to := range []v1alpha1.Container{"mkv", "mp4", "mov"} {
		t.Run(string(to), func(t *testing.T) {
			t.Parallel()
			e := copyOfFile(t, cut, to)
			e.req.Profile.Spec.Audio = v1alpha1.AudioSpec{ConvertLossy: &v1alpha1.AudioLossySpec{
				From: []v1alpha1.LossyAudioCodec{"mp2"}, AudioEncodeSpec: v1alpha1.AudioEncodeSpec{Codec: "aac", Bitrate: "128k"}}}
			source, err := e.conv.prober().ScanPackets(t.Context(), e.src())
			must(err)
			var stages []string
			e.conv.Progress = func(p Progress) {
				if p.Percent < 0 || p.Percent > 100 || p.RemainingSeconds < 0 {
					t.Errorf("%+v", p)
				}
				if !slices.Contains(stages, p.Stage) {
					stages = append(stages, p.Stage)
				}
			}
			r := e.mustConvert()
			if want := []string{StageChecking, StageCopying, StageVerifying, StagePublishing}; !slices.Equal(stages, want) {
				t.Errorf("stages %q", stages)
			}
			if got := e.streams(e.out(r.Output)); got != "h264/320x240/yuv420p ac3/deu aac/eng" {
				t.Error(got)
			}
			result, err := e.conv.prober().ScanPackets(t.Context(), e.out(r.Output))
			must(err)
			if n := result[0].Packets; n != source[0].Packets || n < 60 {
				t.Errorf("%d frames, expected %d", n, source[0].Packets)
			}
			if got := probe(t, e.out(r.Output), "stream=sample_aspect_ratio"); !strings.HasPrefix(got, "16:11") {
				t.Errorf("pixels %q", got)
			}
			// MKV has no way to skip frames.
			early, warned := source[0].BeforeFirst(), strings.Contains(strings.Join(r.Warnings, "\n"), "players skip them")
			if early == 0 || warned != (to != "mkv") || result[0].Hidden > early {
				t.Errorf("%d early frames, %d hidden, warnings %q", early, result[0].Hidden, r.Warnings)
			}
			if r.OutputVideo != r.SourceVideo {
				t.Errorf("%+v", r)
			}
		})
	}
}

func TestCopyKeepsColoursAndPosition(t *testing.T) {
	t.Parallel()
	colours := func(transfer string) string {
		return " -pix_fmt yuv420p10le -color_primaries bt2020 -colorspace bt2020nc -color_range tv -color_trc " + transfer
	}
	const x265 = "-c:v libx265 -preset ultrafast -x265-params log-level=error:repeat-headers=1:colorprim=bt2020:colormatrix=bt2020nc"
	const hdr10 = ":hdr10=1:transfer=smpte2084:max-cll=1000,400:master-display=G(13250,34500)B(7500,3000)R(34000,16000)WP(15635,16450)L(10000000,50)"
	for _, tc := range []struct{ name, args, to string }{
		{"HDR10", x265 + hdr10 + colours("smpte2084"), "mkv mp4 mov"},
		{"HLG", x265 + ":transfer=arib-std-b67" + colours("arib-std-b67"), "mkv mp4 mov"},
		{"HLG in VP9", "-c:v libvpx-vp9 -cpu-used 8" + colours("arib-std-b67"), "mkv mp4"},
	} {
		path := filepath.Join(t.TempDir(), "a.nut")
		if tc.name == "HLG in VP9" {
			path = filepath.Join(filepath.Dir(path), "a.webm")
		}
		must(ffmpeg(append(clip(tc.args), path)...))
		for to := range strings.FieldsSeq(tc.to) {
			t.Run(tc.name+" to "+to, func(t *testing.T) { copyOfFile(t, path, v1alpha1.Container(to)).mustConvert() })
		}
	}

	dir := t.TempDir()
	plain, mirrored := filepath.Join(dir, "plain.mkv"), filepath.Join(dir, "phone.mp4")
	must(ffmpeg(append(clip("-c:v libx264"), plain)...))
	must(ffmpeg("-display_rotation", "90", "-display_hflip", "-i", plain, "-c", "copy", mirrored))
	for _, to := range []v1alpha1.Container{"mkv", "mov"} {
		e := copyOfFile(t, mirrored, to)
		if r := e.mustConvert(); r.OutputVideo != "h264 240x320" {
			t.Errorf("%+v", r)
		}
	}
}

// addDolbyVision writes a description of Dolby Vision into the header of an MP4 file
// whose index is at the end. ffmpeg cannot make such videos.
func addDolbyVision(t *testing.T, path string, profile, compatible byte, tag string) {
	t.Helper()
	d, err := os.ReadFile(path)
	must(err)
	box := make([]byte, 32)
	binary.BigEndian.PutUint32(box, 32)
	copy(box[4:], "dvcC")
	if profile > 7 {
		copy(box[4:], "dvvC")
	}
	copy(box[8:], []byte{1, 0, profile << 1, 5<<3 | 4 | 1, compatible << 4}) // level 5, metadata and base layer
	at, end := 0, len(d)
	for _, name := range []string{"moov", "trak", "mdia", "minf", "stbl", "stsd", "hvc1"} {
		for string(d[at+4:at+8]) != name {
			if at += int(binary.BigEndian.Uint32(d[at:])); at >= end {
				t.Fatalf("no %s", name)
			}
		}
		size := binary.BigEndian.Uint32(d[at:])
		binary.BigEndian.PutUint32(d[at:], size+32)
		end = at + int(size)
		switch name {
		case "hvc1":
			copy(d[at+4:], tag)
		case "stsd":
			at += 16
		default:
			at += 8
		}
	}
	must(os.WriteFile(path, slices.Insert(d, end, box...), 0o600))
}

func TestCopyDolbyVision(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	video := func(name string, profile, compatible byte, tag string) string {
		path := filepath.Join(dir, name)
		must(ffmpeg("-i", hevcClip, "-map", "0:v", "-t", "1", "-c", "copy", "-tag:v", "hvc1", "-f", "mp4", path))
		addDolbyVision(t, path, profile, compatible, tag)
		return path
	}
	eight, five := video("8.m4v", 8, 1, "hvc1"), video("5.m4v", 5, 0, "dvh1")
	for _, tc := range []struct {
		source  string
		to      v1alpha1.Container
		allowed bool
	}{{eight, "mkv", true}, {eight, "mp4", true}, {eight, "mov", false}, {five, "mkv", true}, {five, "mp4", false}, {five, "mov", false}} {
		e := copyOfFile(t, tc.source, tc.to)
		if !tc.allowed {
			e.refused(plan.ErrUnsupported, "Dolby Vision profile")
			continue
		}
		info, err := e.conv.prober().Probe(t.Context(), e.src())
		must(err)
		r := e.mustConvert()
		result, err := e.conv.prober().Probe(t.Context(), e.out(r.Output))
		must(err)
		if a, b := info.Streams[0].DolbyVision(), result.Streams[0].DolbyVision(); a == nil || b == nil || *a != *b {
			t.Errorf("%s to %s: %+v became %+v", tc.source, tc.to, a, b)
		}
	}
	// What would happen without the special option.
	e := copyOfFile(t, eight, "mp4")
	e.fakeFFmpeg(`a=(); for x in "$@"; do case "$x" in -strict|unofficial) ;; *) a+=("$x");; esac; done; exec ffmpeg "${a[@]}"`)
	e.refused(ErrVerify, "Dolby Vision")
}

// ffmpeg copies all of these and reports success.
func TestCopyRefusesSilentDamage(t *testing.T) {
	t.Parallel()
	t.Run("no times", func(t *testing.T) {
		for _, to := range []v1alpha1.Container{"mkv", "mp4"} {
			copyEnv(t, "a.avi", to, clip("-c:v libx264 -bf 2 -bsf:v h264_mp4toannexb")...).refused(plan.ErrUnsupported, "do not say when they are shown")
		}
	})
	t.Run("hidden frames", func(t *testing.T) {
		full, cut := filepath.Join(t.TempDir(), "full.mp4"), filepath.Join(t.TempDir(), "cut.mp4")
		must(ffmpeg(append(clip("-c:v libx264 -g 50 -bf 3"), full)...))
		must(ffmpeg("-ss", "0.9", "-i", full, "-c", "copy", cut))
		copyOfFile(t, cut, "mkv").refused(plan.ErrUnsupported, "must not show")
		if r := copyOfFile(t, cut, "mov").mustConvert(); r.Output != "cut.mov" {
			t.Errorf("%+v", r)
		}
	})
	t.Run("changing settings", func(t *testing.T) {
		changing, steady := changingHEVC(t)
		for _, to := range []v1alpha1.Container{"mp4", "mov"} {
			copyOfFile(t, changing, to).refused(plan.ErrUnsupported, "change their settings")
			copyOfFile(t, steady, to).mustConvert()
		}
		e := copyOfFile(t, changing, "mkv")
		r := e.mustConvert()
		if problems := decodeErrors(t, e.out(r.Output)); problems != "" {
			t.Errorf("damaged: %.300s", problems)
		}
	})
	t.Run("transparent", func(t *testing.T) {
		args := clip("-vf format=yuva420p,colorchannelmixer=aa=0.5,format=yuva420p -c:v libvpx-vp9 -cpu-used 8 -auto-alt-ref 0 -t 0.5")
		copyEnv(t, "a.webm", "mp4", args...).refused(plan.ErrUnsupported, "transparent")
		copyEnv(t, "a.webm", "mkv", args...).mustConvert()
	})
	t.Run("full range only in the header", func(t *testing.T) { // MOV says that it is the limited range
		args := clip("-c:v libx264")
		plain, full := filepath.Join(t.TempDir(), "plain.mkv"), filepath.Join(t.TempDir(), "full.mkv")
		must(ffmpeg(append(args, plain)...))
		must(ffmpeg("-i", plain, "-c", "copy", "-color_range", "pc", full))
		copyOfFile(t, full, "mov").refused(ErrVerify, "colour range")
	})
	t.Run("3D", func(t *testing.T) {
		args := clip("-c:v libx264 -metadata:s:v stereo_mode=left_right")
		copyEnv(t, "a.mkv", "mp4", args...).refused(plan.ErrUnsupported, "3D")
	})
}

// A faulty ffmpeg, or a case that nobody thought of, must not cost the original.
func TestCopyChecksTheResult(t *testing.T) {
	t.Parallel()
	source := filepath.Join(t.TempDir(), "a.ts")
	must(ffmpeg("-f", "lavfi", "-i", small, "-f", "lavfi", "-i", "sine=d=2", "-c:v", "libx264", "-bf", "2", "-c:a", "ac3", source))
	// Only the copy has "-copyinkf:0", not the checksum.
	filter := func(options string) string {
		return `a=(); for x in "$@"; do a+=("$x"); if [ "$x" = -copyinkf:0 ]; then a+=(` + options + `); fi; done; exec ffmpeg "${a[@]}"`
	}
	for _, tc := range []struct{ name, script, want string }{
		{"one frame with other bytes", filter(`-bsf:0 'noise=amount=if(eq(n\,30)\,200\,0)'`), "not the same as the original"},
		{"one frame less", filter(`-bsf:0 'noise=amount=0:drop=eq(n\,30)'`), "has 49 frames, expected 50"},
		{"one frame late", filter(`-bsf:0 'setts=pts=if(eq(N\,30)\,PTS+900\,PTS)'`), "frame 31 of the copied video is shown at a different time"},
		{"late sound", filter(`-bsf:1 'setts=ts=TS+9000'`), "moved by 100ms against the video"},
		{"no checksum", `ffmpeg "$@"; for x in "$@"; do case "$x" in file:*.source-hash) echo -n > "${x#file:}";; esac; done`, "no checksum"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			e := copyOfFile(t, source, "mkv")
			e.fakeFFmpeg(tc.script)
			e.refused(ErrVerify, tc.want)
		})
	}
	t.Run("nothing changed", func(t *testing.T) { // the scripts themselves do no harm
		t.Parallel()
		e := copyOfFile(t, source, "mkv")
		e.fakeFFmpeg(filter(`-bsf:0 null`))
		e.mustConvert()
	})
}

func TestCheckCopy(t *testing.T) {
	t.Parallel()
	matrix := func(a, b, c, d string) string {
		return "\n00000000: " + a + " " + b + " 0\n00000001: " + c + " " + d + " 0\n00000002: 0 0 1073741824\n"
	}
	type file struct {
		video        media.Stream
		track, sound media.Track
	}
	good := func() file {
		return file{
			video: media.Stream{Type: "video", Codec: "hevc", PixelFormat: "yuv420p", PixelShape: "16:11", FieldOrder: "tb", CodecTag: "hvc1",
				Primaries: "bt2020", Transfer: "arib-std-b67", Matrix: "bt2020nc", Range: "tv", Tags: map[string]string{"alpha_mode": "1"},
				SideData: []media.SideData{{Type: "Display Matrix", Matrix: matrix("0", "-65536", "65536", "0")}, {Type: "Ambient viewing environment"},
					{Type: "DOVI configuration record", DolbyVision: media.DolbyVision{Profile: 8, Metadata: 1, Compatible: 1}}}},
			track: media.Track{Packets: 3, Hidden: 1, Times: []int32{0, -800, -400}},
			sound: media.Track{Packets: 9, Start: 10 * time.Millisecond, Shown: 10 * time.Millisecond},
		}
	}
	for _, tc := range []struct {
		name   string
		change func(*file)
		want   string // empty means that the difference is fine
	}{
		{"same", func(*file) {}, ""},
		{"label of the lines", func(f *file) { f.video.FieldOrder = "tt" }, ""},
		{"rounded shape", func(f *file) { f.video.PixelShape = "1455:1000" }, ""},
		{"moved as a whole", func(f *file) {
			f.track.Start += time.Second
			f.track.Shown += time.Second
			f.sound.Start += time.Second
		}, ""},
		{"frames", func(f *file) { f.track.Packets = 2 }, "2 frames, expected 3"},
		{"hidden before the first", func(f *file) { f.track.Hidden = 3 }, ""},
		{"hidden", func(f *file) { f.track.Hidden = 2 }, "skip 2 frames"},
		{"times", func(f *file) { f.track.Times = []int32{0, -800, -421} }, "frame 3"},
		{"sound", func(f *file) { f.sound.Start += 60 * time.Millisecond }, "moved by 60ms"},
		{"sound too early", func(f *file) { f.sound.Start -= 60 * time.Millisecond }, "moved by -60ms"},
		{"pixels", func(f *file) { f.video.PixelFormat = "yuv420p10le" }, "pixel format"},
		{"primaries", func(f *file) { f.video.Primaries = "" }, "primaries"},
		{"transfer", func(f *file) { f.video.Transfer = "unknown" }, "transfer"},
		{"matrix", func(f *file) { f.video.Matrix = "bt709" }, "matrix"},
		{"usual range not written", func(f *file) { f.video.Range = "" }, ""},
		{"range", func(f *file) { f.video.Range = "pc" }, "range"},
		{"shape", func(f *file) { f.video.PixelShape = "" }, "shape"},
		{"interlaced", func(f *file) { f.video.FieldOrder = "progressive" }, "interlaced"},
		{"turned back", func(f *file) { f.video.SideData[0].Matrix = matrix("0", "65536", "-65536", "0") }, "turn"},
		{"mirrored", func(f *file) { f.video.SideData[0].Matrix = matrix("0", "-65536", "-65536", "0") }, "turn"},
		{"not turned", func(f *file) { f.video.SideData = f.video.SideData[1:] }, "turn"},
		{"alpha", func(f *file) { f.video.Tags = nil }, "transparent"},
		{"Dolby Vision", func(f *file) { f.video.SideData[2].Compatible = 0 }, "Dolby Vision"},
		{"no Dolby Vision", func(f *file) { f.video.SideData = f.video.SideData[:2] }, "Dolby Vision"},
		{"other data", func(f *file) { f.video.SideData[1].Type = "x" }, "Ambient"},
	} {
		a, b := good(), good()
		tc.change(&b)
		sound := media.Stream{Index: 1, Type: "audio"}
		pl := &plan.Plan{Outputs: []plan.Output{{Source: a.video, Encoder: "copy"}, {Source: sound, Encoder: "copy"}}}
		err := checkCopy(pl, media.Tracks{0: a.track, 1: a.sound}, &media.Info{Streams: []media.Stream{b.video, sound}}, media.Tracks{0: b.track, 1: b.sound})
		switch {
		case tc.want == "" && err != nil:
			t.Errorf("%s: %v", tc.name, err)
		case tc.want != "" && (!errors.Is(err, ErrVerify) || !strings.Contains(err.Error(), tc.want)):
			t.Errorf("%s: got %v, want %q", tc.name, err, tc.want)
		}
	}
	if hiddenStart(media.Track{Hidden: 1}, media.Track{Hidden: 1}) != "" || !strings.Contains(hiddenStart(media.Track{Hidden: 1}, media.Track{Hidden: 3}), "first 2 frames") {
		t.Error("wrong warning about hidden frames")
	}
	// Converted sound is compared from where it can be heard.
	a := good()
	b := a.sound
	b.Shown += 60 * time.Millisecond
	pl := &plan.Plan{Outputs: []plan.Output{{Source: a.video, Encoder: "copy"}, {Source: media.Stream{Index: 1, Type: "audio"}, Encoder: "aac"}}}
	if err := checkCopy(pl, media.Tracks{0: a.track, 1: a.sound}, &media.Info{Streams: []media.Stream{a.video, {Index: 1}}}, media.Tracks{0: a.track, 1: b}); !errors.Is(err, ErrVerify) {
		t.Errorf("converted sound: %v", err)
	}
}

func TestNothingToCopy(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, args string
		to         v1alpha1.Container
		output     string
		moved      bool
	}{
		{"a.mkv", "-c:v libx264", "mkv", "a.mkv", true},
		{"a.mp4", "-c:v libx264", "mp4", "a.mp4", true},
		{"a.mov", "-c:v libx264", "mov", "a.mov", true},
		{"webm.mkv", "-c:v libvpx -f webm", "mkv", "webm.mkv", false},
		{"mov.mp4", "-c:v libx264 -f mov", "mp4", "mov.mp4", false},
		{"apple.mp4", "-c:v libx265 -preset ultrafast -x265-params log-level=error", "mp4", "apple.mp4", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			e := copyEnv(t, tc.name, tc.to, clip(tc.args)...)
			before, err := os.ReadFile(e.src())
			must(err)
			r := e.mustConvert()
			after, err := os.ReadFile(e.out(tc.output))
			must(err)
			if (r.Action == "moved") != tc.moved || bytes.Equal(before, after) != tc.moved {
				t.Errorf("%+v", r)
			}
			if tc.moved && len(files(t, e.req.Folders.Trash)) > 0 {
				t.Error("the only copy is in the trash")
			}
		})
	}
}

// The fallback of minSavingPercent copies too, and has the same limits.
func TestKeptVideoHasTimes(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	avi, transparent := filepath.Join(dir, "a.avi"), filepath.Join(dir, "a.webm")
	must(ffmpeg(append(clip("-c:v libx264 -crf 45 -bf 2 -bsf:v h264_mp4toannexb"), avi)...))
	must(ffmpeg(append(clip("-vf format=yuva420p,colorchannelmixer=aa=0.5,format=yuva420p -c:v libvpx-vp9 -cpu-used 8 -auto-alt-ref 0 -crf 60 -b:v 0 -t 0.5"), transparent)...))
	for _, path := range []string{avi, transparent} {
		e := newEnv(t, path, filepath.Base(path), "gameplay-h265")
		spec := &e.req.Profile.Spec
		spec.Container, spec.Verify.MinSavingPercent = "mp4", 90
		spec.Video.X265 = nil
		if path == avi {
			spec.Video.X264 = &v1alpha1.X264Spec{Preset: "ultrafast", CRF: []v1alpha1.CRFRule{{Value: 20}}}
		} else {
			spec.Video.VP9 = &v1alpha1.VP9Spec{Speed: 4, CRF: []v1alpha1.CRFRule{{Value: 30}}}
		}
		r := e.mustConvert()
		if r.VideoKept || !strings.Contains(strings.Join(r.Warnings, "\n"), "cannot be copied without a loss") {
			t.Errorf("%s: kept %v, warnings %q", path, r.VideoKept, r.Warnings)
		}
	}
}
