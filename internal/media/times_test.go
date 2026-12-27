package media

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestVideoTimes(t *testing.T) {
	tracks := func(lines ...string) Track {
		tr := Tracks{}
		for _, l := range lines {
			tr.add("codec_type=video|stream_index=0|" + l)
		}
		return tr[0]
	}
	a := tracks("pts_time=1.0|flags=KD_", "pts_time=1.08|flags=_D_", "pts_time=1.04|flags=___", "pts_time=0.9|flags=___", "pts_time=N/A|dts_time=1.2|flags=___")
	if a.Hidden != 2 || a.NoTime != 1 || a.Start != 900*time.Millisecond || a.Shown != 900*time.Millisecond || !slices.Equal(a.Times, []int32{0, 800, 400, -1000}) {
		t.Errorf("%+v", a)
	}
	if n := a.BeforeFirst(); n != 1 {
		t.Errorf("%d before the first", n)
	}
	if b := tracks("pts_time=-0.5|flags=KD_", "pts_time=0|flags=K__"); b.Start != -500*time.Millisecond || b.Shown != 0 {
		t.Errorf("%+v", b)
	}
	// A jump that does not fit must not look like a normal time.
	if b := tracks("pts_time=0", "pts_time=300000", "pts_time=1"); b.NoTime != 1 || len(b.Times) != 2 {
		t.Errorf("%+v", b)
	}

	src := tracks("pts_time=10", "pts_time=10.04", "pts_time=10.08")
	for _, tc := range []struct {
		name   string
		other  Track
		packet int
		same   bool
	}{
		{"moved and rounded", tracks("pts_time=0.001", "pts_time=0.040", "pts_time=0.082"), 3, true},
		{"one frame later", tracks("pts_time=0", "pts_time=0.043", "pts_time=0.08"), 1, false},
		{"one frame earlier", tracks("pts_time=0", "pts_time=0.04", "pts_time=0.077"), 2, false},
		{"one frame less", tracks("pts_time=0", "pts_time=0.04"), 2, false},
	} {
		if n, same := src.SameTimes(tc.other, 2*time.Millisecond); n != tc.packet || same != tc.same {
			t.Errorf("%s: %d %v", tc.name, n, same)
		}
	}
	// The difference of the extremes does not fit into 32 bits.
	if _, same := (Track{Times: []int32{-2e9}}).SameTimes(Track{Times: []int32{2e9}}, time.Second); same {
		t.Error("overflow")
	}
}

func TestContainerOf(t *testing.T) {
	const mkv, mp4 = "matroska,webm", "mov,mp4,m4a,3gp,3g2,mj2"
	for i, tc := range []struct{ start, format, brand, want string }{
		{"\x1a\x45\xdf\xa3\xa3\x42\x82\x88matroska", mkv, "", "mkv"},
		{"\x1a\x45\xdf\xa3\xa3\x42\x82\x84webm", mkv, "", ""},
		{"", mkv, "", ""},
		{"", mp4, "isom", "mp4"}, {"", mp4, "mp42", "mp4"}, {"", mp4, "qt  ", "mov"},
		{"", mp4, "3gp5", ""}, {"", mp4, "", ""}, {"", "avi", "", ""}, {"", "avi", "isom", ""},
	} {
		path := filepath.Join(t.TempDir(), fmt.Sprint(i))
		if err := os.WriteFile(path, []byte(tc.start), 0o600); err != nil {
			t.Fatal(err)
		}
		if got, err := containerOf(path, tc.format, tc.brand, nil); err != nil || got != tc.want {
			t.Errorf("%+v: got %q, %v", tc, got, err)
		}
	}
	if _, err := containerOf("/nonexistent", mkv, "", nil); err == nil {
		t.Error("a file that cannot be read must be an error")
	}
}

func TestContainerOfAudioFiles(t *testing.T) {
	const mp4 = "mov,mp4,m4a,3gp,3g2,mj2"
	for _, tc := range []struct{ path, format, brand, codecs, want string }{
		{"a.mp3", "mp3", "", "mp3", "mp3"}, {"a.flac", "flac", "", "flac", "flac"},
		{"a.ogg", "ogg", "", "opus", "opus"}, {"a.ogg", "ogg", "", "vorbis", ""}, {"a.ogg", "ogg", "", "opus opus", ""}, {"a.ogg", "ogg", "", "", ""},
		{"a", mp4, "M4A ", "aac", "m4a"}, {"a", mp4, "M4B ", "aac", "m4a"},
		{"a.M4A", mp4, "isom", "aac", "m4a"}, {"a.m4b", mp4, "mp42", "aac", "m4a"}, {"a.mp4", mp4, "isom", "aac", "mp4"},
		{"a.wav", "wav", "", "pcm_s16le", ""},
	} {
		var audio []Stream
		for _, c := range strings.Fields(tc.codecs) {
			audio = append(audio, Stream{Type: "audio", Codec: c})
		}
		if got, err := containerOf(tc.path, tc.format, tc.brand, audio); err != nil || got != tc.want {
			t.Errorf("%+v: got %q, %v", tc, got, err)
		}
	}
}
