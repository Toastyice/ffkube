package media

import (
	"context"
	"encoding/json"
	"errors"
	"os/exec"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestTracks(t *testing.T) {
	tr := Tracks{}
	for _, l := range []string{
		"stream_index=0|pts_time=5.000000|dts_time=4.9|duration_time=0.5|size=10",
		"stream_index=0|pts_time=4.500000|dts_time=5.0|duration_time=0.5|size=20", // B-frame
		"stream_index=0|pts_time=N/A|dts_time=5.5|duration_time=N/A|size=30",
		"stream_index=1|pts_time=-0.02|dts_time=-0.02|duration_time=0.02|size=1",
		"", "garbage", "stream_index=x|size=1",
	} {
		tr.add(l)
	}
	want := Track{Packets: 3, Bytes: 60, Start: 4500 * time.Millisecond, End: 5500 * time.Millisecond, Shown: 4500 * time.Millisecond, NoTime: 1, timed: true}
	if len(tr) != 2 || !reflect.DeepEqual(tr[0], want) || tr[1].Span() != 20*time.Millisecond || tr.End() != want.End {
		t.Errorf("%+v", tr)
	}
}

// The first packet of some files has no time.
func TestTrackStartsAtFirstTime(t *testing.T) {
	tr := Tracks{}
	for _, l := range []string{
		"stream_index=0|pts_time=N/A|dts_time=N/A|duration_time=0.5|size=10",
		"stream_index=0|pts_time=5.0|dts_time=5.0|duration_time=0.5|size=10",
		"stream_index=0|pts_time=5.5|dts_time=5.5|duration_time=0.5|size=10",
		"stream_index=1|pts_time=-3.0|dts_time=N/A|duration_time=1.0|size=10",
	} {
		tr.add(l)
	}
	if tr[0].Start != 5*time.Second || tr[0].End != 6*time.Second || tr[1].End != -2*time.Second {
		t.Errorf("%+v", tr)
	}
}

func TestNormalizeLanguage(t *testing.T) {
	for in, want := range map[string]string{"ja": "jpn", "JPN": "jpn", "ja-JP": "jpn", " en ": "eng", "ger": "deu", "": "und", "xyz": "xyz"} {
		if got := NormalizeLanguage(in); got != want {
			t.Errorf("%q: got %q, want %q", in, got, want)
		}
	}
	if got := (Stream{Tags: map[string]string{"LANGUAGE": "ja"}}).Language(); got != "jpn" {
		t.Error(got)
	}
}

func TestProbeErrors(t *testing.T) {
	err := exec.Command("false").Run()
	if !errors.Is(probeError(context.Background(), err, "bad"), ErrUnreadable) {
		t.Error("a normal exit means the file is bad")
	}
	if errors.Is(probeError(context.Background(), exec.ErrNotFound, ""), ErrUnreadable) {
		t.Error("a missing program says nothing about the file")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if !errors.Is(probeError(ctx, err, ""), context.Canceled) {
		t.Error("cancelling says nothing about the file")
	}
}

// The texts are what ffprobe prints.
func TestHDR(t *testing.T) {
	for in, want := range map[string]string{
		`{}`:                                                        "",
		`{"color_transfer": "bt709"}`:                               "",
		`{"color_transfer": "bt2020-10"}`:                           "", // many colours, but not bright
		`{"color_transfer": "smpte2084"}`:                           "HDR10",
		`{"color_transfer": "arib-std-b67"}`:                        "HLG",
		`{"codec_tag_string": "dvh1"}`:                              "Dolby Vision",
		`{"frame": "HDR Dynamic Metadata SMPTE2094-40 (HDR10+)"}`:   "HDR10+",
		`{"frame": "HDR Dynamic Metadata CUVA 005.1 2021 (Vivid)"}`: "HDR with dynamic metadata",
		`{"frame": "Dolby Vision RPU Data"}`:                        "Dolby Vision",
		`{"frame": "Dolby Vision Metadata"}`:                        "Dolby Vision",
		`{"frame": "Content light level metadata"}`:                 "HDR10",
		`{"color_transfer": "smpte2084", "side_data_list": [{"side_data_type": "Mastering display metadata"}, {"side_data_type": "DOVI configuration record", "dv_profile": 8}]}`: "Dolby Vision",
	} {
		var s Stream
		if err := json.Unmarshal([]byte(in), &s); err != nil {
			t.Fatal(err)
		}
		if name, ok := strings.CutPrefix(in, `{"frame": `); ok {
			s.FrameData = []SideData{{Type: "Mastering display metadata"}, {Type: strings.Trim(name, `"}`)}}
			s.Transfer = "smpte2084"
		}
		if got := s.HDR(); got != want {
			t.Errorf("%s: got %q, want %q", in, got, want)
		}
	}
}

func TestShownSize(t *testing.T) {
	for in, want := range map[string][2]int{
		`{}`: {1920, 1080},
		`{"side_data_list": [{"side_data_type": "Display Matrix", "rotation": -90}]}`:  {1080, 1920},
		`{"side_data_list": [{"side_data_type": "Display Matrix", "rotation": 270}]}`:  {1080, 1920},
		`{"side_data_list": [{"side_data_type": "Display Matrix", "rotation": -180}]}`: {1920, 1080},
	} {
		s := Stream{Width: 1920, Height: 1080}
		if err := json.Unmarshal([]byte(in), &s); err != nil {
			t.Fatal(err)
		}
		if w, h := s.ShownSize(); w != want[0] || h != want[1] {
			t.Errorf("%s: got %dx%d, want %v", in, w, h, want)
		}
	}
}

func TestMasteringDisplay(t *testing.T) {
	full := SideData{Type: "Mastering display metadata", RedX: "1/2", RedY: "1/4", GreenX: "1/2", GreenY: "1/4", BlueX: "1/2", BlueY: "1/4",
		WhiteX: "1/2", WhiteY: "1/4", MinLuminance: "1/10000", MaxLuminance: "10000000/10000"}
	noBrightness := full
	noBrightness.MaxLuminance = ""
	if got := (Stream{FrameData: []SideData{{Type: "other"}, full}}).MasteringDisplay(); len(got) != 10 || got[0] != 0.5 || got[9] != 1000 {
		t.Errorf("got %v", got)
	}
	for _, d := range [][]SideData{nil, {noBrightness}, {{Type: "Mastering display metadata"}}} {
		if got := (Stream{SideData: d}).MasteringDisplay(); got != nil {
			t.Errorf("%+v: got %v, want nothing", d, got)
		}
	}
}
