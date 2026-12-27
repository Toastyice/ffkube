package convert

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Toastyice/ffkube/api/v1alpha1"
	"github.com/Toastyice/ffkube/internal/media"
	"github.com/Toastyice/ffkube/internal/plan"
	"github.com/Toastyice/ffkube/internal/profile"
)

const songTags = ";FFMETADATA1\ntitle=Süßer = Song\nartist=Somebody\nalbum=Record\nalbum_artist=Band\ntrack=3/12\ngenre=Jazz\ndate=2001\n" +
	"REPLAYGAIN_TRACK_GAIN=-6.5 dB\nMOOD=happy\n"

const songChapters = "[CHAPTER]\nTIMEBASE=1/1000\nSTART=0\nEND=2000\ntitle=One\n[CHAPTER]\nTIMEBASE=1/1000\nSTART=2000\nEND=6000\ntitle=Two\n"

// musicEnv makes a song of 6 seconds. args describe the file, with the sound as input 0, the
// cover as 1 and the tags as 2.
func musicEnv(t *testing.T, name string, container v1alpha1.Container, chapters bool, args ...string) (e *env, cover []byte) {
	t.Helper()
	e = newEnv(t, animeClip, name, "gameplay-h265")
	dir := t.TempDir()
	picture, tags := filepath.Join(dir, "c.jpg"), filepath.Join(dir, "tags")
	text := songTags
	if chapters {
		text += songChapters
	}
	must(os.WriteFile(tags, []byte(text), 0o600))
	must(ffmpeg("-f", "lavfi", "-i", "testsrc2=s=600x600", "-frames:v", "1", picture))
	must(ffmpeg(slices.Concat([]string{"-f", "lavfi", "-i", "sine=440:r=44100:d=6,aformat=channel_layouts=stereo", "-i", picture, "-i", tags,
		"-map_metadata", "2", "-map_chapters", "2"}, args, []string{e.src()})...))
	rule := v1alpha1.AudioEncodeSpec{Codec: container.AudioCodec(), Bitrate: "128k"}
	if rule.Codec == "flac" {
		rule.Bitrate = ""
	}
	spec := v1alpha1.TranscodeProfileSpec{Container: container, Audio: v1alpha1.AudioSpec{ConvertLossless: &rule}}
	if rule.Codec != "flac" {
		spec.Audio.ConvertLossy = &v1alpha1.AudioLossySpec{From: []v1alpha1.LossyAudioCodec{"aac", "mp3", "opus", "vorbis"}, AudioEncodeSpec: rule}
	}
	must(profile.Prepare(&spec))
	e.req.Profile.Spec = spec
	cover, err := os.ReadFile(picture)
	must(err)
	return e, cover
}

func (e *env) probe(path string) *media.Info {
	e.Helper()
	info, err := e.conv.prober().Probe(e.Context(), path)
	if err != nil {
		e.Fatal(err)
	}
	return info
}

// tagOf looks where the format has its tags, whatever the case.
func tagOf(info *media.Info, name string) string {
	tags := info.Tags
	if info.TagsInTrack {
		tags = info.OfType("audio")[0].Tags
	}
	for k, v := range tags {
		if strings.EqualFold(k, name) {
			return v
		}
	}
	return ""
}

var withCover = []string{"-map", "0", "-map", "1", "-c:v", "copy", "-disposition:v", "attached_pic"}

func TestMusic(t *testing.T) {
	t.Parallel()
	sources := map[string][]string{
		"song.flac": append(slices.Clone(withCover), "-c:a", "flac"),
		"song.mp3":  append(slices.Clone(withCover), "-c:a", "libmp3lame"),
		"song.m4a":  append(slices.Clone(withCover), "-c:a", "alac"),
		"song.ogg":  {"-map", "0", "-c:a", "libvorbis"},
		"song.mka":  {"-map", "0", "-c:a", "wavpack", "-metadata:s:a:0", "language=ger"},
	}
	formats := map[v1alpha1.Container]struct{ name, codec string }{
		"opus": {"song.opus", "opus"}, "m4a": {"song.m4a", "aac"}, "mp3": {"song.mp3", "mp3"}, "flac": {"song.flac", "flac"},
	}
	for source, args := range sources {
		for container, want := range formats {
			if source == want.name && container != "m4a" || container == "flac" && (source == "song.mp3" || source == "song.ogg") {
				continue // moved, or a lossy file, which FLAC is not for
			}
			t.Run(source+" to "+string(container), func(t *testing.T) {
				t.Parallel()
				e, picture := musicEnv(t, source, container, true, args...)
				before := e.probe(e.src())
				r := e.mustConvert()
				e.published(want.name)
				if r.OutputVideo != want.codec+" 2ch" || r.SourceVideo == "" || r.Frames != 0 {
					t.Errorf("%+v", r)
				}
				got := e.probe(e.out(r.Output))
				if got.Container != string(container) || got.Duration.Round(1e8).Seconds() != 6 {
					t.Errorf("%s, %s", got.Container, got.Duration)
				}
				data, err := os.ReadFile(e.out(r.Output))
				must(err)
				// Old devices know only version 3 of the tags, and Apple's look at the brand.
				start := map[v1alpha1.Container]string{"mp3": "ID3\x03", "m4a": "\x00\x00\x00\x1cftypM4A "}[container]
				if !strings.HasPrefix(string(data), start) {
					t.Errorf("starts with %q", data[:16])
				}
				for name, value := range map[string]string{"title": "Süßer = Song", "artist": "Somebody", "album": "Record", "album_artist": "Band",
					"track": "3/12", "genre": "Jazz", "date": "2001"} {
					if v := tagOf(got, name); v != value {
						t.Errorf("%s is %q", name, v)
					}
				}
				for _, name := range []string{"HANDLER_NAME", "DURATION", "MAJOR_BRAND"} {
					if v := tagOf(got, name); v != "" && container != "m4a" {
						t.Errorf("%s=%s does not belong to the music", name, v)
					}
				}
				// Only tags that the source had can be lost, and M4A cannot store all.
				lost := tagOf(before, "MOOD") != "" && container == "m4a"
				if warned := strings.Contains(strings.Join(r.Warnings, "|"), "the new format cannot store 2 tags: MOOD, REPLAYGAIN_TRACK_GAIN"); warned != lost {
					t.Errorf("warnings %q", r.Warnings)
				}
				if !lost && tagOf(got, "MOOD") != tagOf(before, "MOOD") {
					t.Error("the mood is gone")
				}
				if container == "flac" {
					if got.Chapters != 0 || before.Chapters > 0 != strings.Contains(strings.Join(r.Warnings, "|"), "the 2 chapters are lost") {
						t.Errorf("%d chapters, warnings %q", got.Chapters, r.Warnings)
					}
				} else if got.Chapters != before.Chapters {
					t.Errorf("%d chapters, want %d", got.Chapters, before.Chapters)
				}
				for _, w := range r.Warnings {
					if !strings.HasPrefix(w, "the ") && !strings.Contains(w, "loses its language") {
						t.Errorf("warning %q", w)
					}
				}
				e.checkCover(e.out(r.Output), before, picture)
			})
		}
	}
}

// checkCover compares every byte of the picture.
func (e *env) checkCover(path string, before *media.Info, picture []byte) {
	e.Helper()
	isCover := func(s media.Stream) bool { return s.CoverArt() }
	i := slices.IndexFunc(e.probe(path).Streams, isCover)
	if want := slices.ContainsFunc(before.Streams, isCover); (i >= 0) != want {
		e.Errorf("has a cover: %v, want %v", i >= 0, want)
	}
	if i < 0 {
		return
	}
	file := filepath.Join(e.TempDir(), "cover")
	must(ffmpeg("-i", path, "-map", fmt.Sprintf("0:%d", i), "-c", "copy", "-f", "image2pipe", file))
	if got, err := os.ReadFile(file); err != nil || !slices.Equal(got, picture) {
		e.Errorf("the cover has %d bytes, want %d, %v", len(got), len(picture), err)
	}
}

// A picture of some megabytes needs many pages of an Ogg file.
func TestLargeCoverInOpus(t *testing.T) {
	t.Parallel()
	e, _ := musicEnv(t, "song.flac", "opus", false, "-map", "0", "-c:a", "flac")
	dir := t.TempDir()
	picture, song := filepath.Join(dir, "large.png"), filepath.Join(dir, "song.flac")
	must(ffmpeg("-f", "lavfi", "-i", "nullsrc=s=1200x1200,geq=random(1)*255:128:128,format=gray", "-frames:v", "1", picture))
	must(ffmpeg("-i", e.src(), "-i", picture, "-map", "0", "-map", "1", "-c", "copy", "-disposition:v", "attached_pic", "-metadata:s:v", "comment=Cover (back)", song))
	must(os.Rename(song, e.src()))
	want, err := os.ReadFile(picture)
	must(err)
	before := e.probe(e.src())
	r := e.mustConvert()
	e.checkCover(e.out(r.Output), before, want)
	for _, s := range e.probe(e.out(r.Output)).Streams {
		if s.CoverArt() && (s.Tags["comment"] != "Cover (back)" || len(want) < 1e6) {
			t.Errorf("%v, %d bytes", s.Tags, len(want))
		}
	}
}

func TestMusicThatIsMoved(t *testing.T) {
	t.Parallel()
	e, _ := musicEnv(t, "Album/song.opus", "opus", true, "-map", "0", "-c:a", "libopus")
	before, err := os.ReadFile(e.src())
	must(err)
	r := e.mustConvert()
	after, err := os.ReadFile(e.out("Album/song.opus"))
	if err != nil || r.Action != "moved" || r.OutputVideo != "opus 2ch" || !slices.Equal(before, after) {
		t.Errorf("%+v, %v", r, err)
	}
}

// AAC without a container does not say how long it is, and the guess of ffprobe is wrong.
func TestMusicWithoutALength(t *testing.T) {
	t.Parallel()
	e, _ := musicEnv(t, "song.aac", "m4a", false, "-map", "0", "-af", "volume='if(lt(t,3),0,1)':eval=frame", "-c:a", "aac", "-f", "adts")
	guess, err := exec.Command("ffprobe", "-v", "error", "-show_entries", "format=duration", "-of", "csv=p=0", e.src()).Output()
	must(err)
	if strings.HasPrefix(string(guess), "6.") {
		t.Fatalf("the guess %s is right, so this test shows nothing", guess)
	}
	r := e.mustConvert() // copied into the new container
	if got := e.probe(e.out(r.Output)); got.Duration.Round(1e8).Seconds() != 6 || !strings.Contains(strings.Join(r.Warnings, "|"), "header has no duration") {
		t.Errorf("%s, %q", got.Duration, r.Warnings)
	}
}

func TestMusicFailures(t *testing.T) {
	t.Parallel()
	flac := append(slices.Clone(withCover), "-c:a", "flac")
	for _, tc := range []struct {
		name    string
		prepare func(e *env)
		want    error
		message string
	}{
		{"cut off", func(e *env) {
			data, err := os.ReadFile(e.src())
			must(err)
			e.write(e.src(), data[:len(data)/2])
		}, ErrBadInput, "but the content ends at"},
		{"cut off WAV", func(e *env) {
			must(ffmpeg("-f", "lavfi", "-i", "sine=d=6", "-f", "wav", e.src()))
			data, err := os.ReadFile(e.src())
			must(err)
			e.write(e.src(), data[:len(data)/2])
		}, ErrBadInput, "the header says 6s, but the content ends at 3s"},
		{"no sound", func(e *env) {
			must(ffmpeg("-f", "lavfi", "-i", "anullsrc", "-t", "0", "-f", "wav", e.src()))
		}, ErrBadInput, "the audio is empty"},
		{"a video", func(e *env) {
			data, err := os.ReadFile(animeClip)
			must(err)
			e.write(e.src(), data)
		}, plan.ErrUnsupported, "the file has a video"},
		{"half of the sound", func(e *env) {
			e.fakeFFmpeg(`case "$*" in *libopus*) set -- "${@:1:$#-3}" -t 3 "${@: -3}";; esac; exec ffmpeg "$@"`)
		}, ErrVerify, "lasts 3"},
		{"another picture", func(e *env) {
			e.fakeFFmpeg(`case "$*" in *image2pipe*) exec ffmpeg -v error -y -f lavfi -i color=s=600x600 -frames:v 1 -f mjpeg "${@: -1}";; esac; exec ffmpeg "$@"`)
		}, ErrVerify, "the picture #1 video mjpeg 600x600 has"},
		{"no picture", func(e *env) {
			e.fakeFFmpeg(`a=("$@"); for i in "${!a[@]}"; do [ "${a[i]}" = 1:s:0 ] && a[i]=-1; done; exec ffmpeg "${a[@]}"`)
		}, ErrVerify, "expected 2 streams, found 1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			e, _ := musicEnv(t, "song.flac", "opus", false, flac...)
			tc.prepare(e)
			if _, err := e.convert(); !errors.Is(err, tc.want) || !strings.Contains(err.Error(), tc.message) {
				t.Errorf("got %v", err)
			}
			e.untouched()
		})
	}
}

func TestLoudnessOfMusic(t *testing.T) {
	t.Parallel()
	e, _ := musicEnv(t, "song.flac", "mp3", false, append(slices.Clone(withCover), "-c:a", "flac")...)
	e.req.Profile.Spec.Audio.Loudness = &v1alpha1.AudioLoudnessSpec{Target: -16}
	r := e.mustConvert()
	if got := loudnessOf(t, e, e.out(r.Output), "0"); got.Average < -17 || got.Average > -15 {
		t.Errorf("%.1f LUFS", got.Average)
	}
	if v := tagOf(e.probe(e.out(r.Output)), "REPLAYGAIN_TRACK_GAIN"); v != "" || len(r.Warnings) > 0 {
		t.Errorf("gain %q, warnings %q", v, r.Warnings)
	}
}

// Without a video, there are no frames to count.
func TestProgressOfMusic(t *testing.T) {
	t.Parallel()
	e, _ := musicEnv(t, "song.flac", "opus", false, "-map", "0", "-c:a", "flac")
	var seen []Progress
	e.conv.Progress = func(p Progress) { seen = append(seen, p) }
	e.fakeFFmpeg(`case "$*" in *libopus*) printf 'out_time_us=N/A\nspeed=N/A\nprogress=continue\nout_time_us=1500000\nspeed=   3x\nprogress=continue\nout_time_us=9000000\nspeed=3.0x\nprogress=continue\n';; esac; exec ffmpeg "$@"`)
	if _, err := e.convert(); err != nil {
		t.Fatal(err)
	}
	for _, want := range []Progress{
		{Stage: StageEncoding}, {Stage: StageEncoding, Percent: 25, Speed: 3, RemainingSeconds: 1}, {Stage: StageEncoding, Percent: 100, Speed: 3},
	} {
		if !slices.Contains(seen, want) {
			t.Errorf("%+v is missing in %+v", want, seen)
		}
	}
}
