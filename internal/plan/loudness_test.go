package plan

import (
	"math"
	"slices"
	"strings"
	"testing"

	"github.com/Toastyice/ffkube/api/v1alpha1"
	"github.com/Toastyice/ffkube/internal/media"
)

func TestLoudness(t *testing.T) {
	keep, limit := v1alpha1.PeaksKeep, v1alpha1.PeaksLimit
	for _, tc := range []struct {
		name          string
		average, peak float64
		peaks         v1alpha1.PeaksPolicy
		filter, warns string
	}{
		{"quiet", -30, -20, keep, "volume=10.0dB", ""},
		{"too loud", -12, 0, keep, "volume=-8.0dB", ""},
		{"already right", -20.05, 0, keep, "", ""},
		{"peaks are in the way", -30, -8, keep, "volume=6.0dB", "gets -24 instead of -20 LUFS, because its loudest moments would be distorted; peaks: Limit gets closer"},
		{"by default, too", -30, -8, "", "volume=6.0dB", "peaks: Limit"},
		{"no room at all", -30, 0, keep, "", "gets -30 instead of -20"},
		{"a little less is no reason to warn", -30, -11.5, keep, "volume=9.5dB", ""},
		{"limited", -30, -8, limit, "volume=10.0dB,alimiter=limit=0.7943:level=disabled:latency=1", ""},
		{"limited too much", -40, -8, limit, "volume=16.0dB,alimiter=limit=0.7943:level=disabled:latency=1", "gets -24 instead of -20 LUFS, because its loudest moments would be distorted"},
		{"no limiter needed", -30, -20, limit, "volume=10.0dB", ""},
		{"quieter needs no limiter", -12, 0, limit, "volume=-8.0dB", ""},
		{"only faint noise", -70, -75, limit, "", ""},
		{"silent", -70, math.Inf(-1), limit, "", ""},
	} {
		s := track("audio", "flac", "eng")
		s.Channels = 2
		s.Tags["REPLAYGAIN_TRACK_GAIN"] = "-3 dB"
		spec := load(t, "anime-h265")
		spec.Audio = v1alpha1.AudioSpec{ConvertLossless: &v1alpha1.AudioEncodeSpec{Codec: "opus", Bitrate: "128k"},
			Loudness: &v1alpha1.AudioLoudnessSpec{Target: -20, Peaks: tc.peaks}}
		info := file(900*mib, video("h264", 1920, 1080), s)
		p, err := Build(info, spec, Options{})
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(p.Unmeasured(), []int{1}) || len(p.Leveled()) != 0 {
			t.Errorf("%s: not measured are %v, changed %v", tc.name, p.Unmeasured(), p.Leveled())
		}
		if err := p.SetLoudness(info, nil); err == nil {
			t.Errorf("%s: a missing result is no error", tc.name)
		}
		mix := p.Outputs[1].mix()
		if err := p.SetLoudness(info, map[int]media.Loudness{1: {Average: tc.average, Peak: tc.peak}}); err != nil {
			t.Fatal(err)
		}
		if p, err = Build(info, spec, Options{}); err != nil || len(p.Unmeasured()) != 0 {
			t.Fatalf("%s: %v, %v", tc.name, p, err)
		}
		if got := strings.TrimPrefix(strings.TrimPrefix(arg(p, "-filter:1"), mix), ","); got != tc.filter {
			t.Errorf("%s: got %q, want %q", tc.name, got, tc.filter)
		}
		if got := strings.Join(p.Warning, "|"); (tc.warns == "") != (got == "") || !strings.Contains(got, tc.warns) || tc.peaks == limit && strings.Contains(got, "peaks: Limit") {
			t.Errorf("%s: warnings %q", tc.name, got)
		}
		if cleared := slices.Contains(p.Outputs[1].ClearTag, "REPLAYGAIN_TRACK_GAIN"); cleared != (tc.filter != "") {
			t.Errorf("%s: note for players removed: %v", tc.name, cleared)
		}
	}
}

func TestLoudnessOfEachTrack(t *testing.T) {
	surround, lossless := track("audio", "ac3", "eng"), track("audio", "flac", "ger")
	surround.Channels, lossless.Channels = 6, 2
	spec := load(t, "anime-h265")
	spec.Audio = v1alpha1.AudioSpec{AddStereo: &v1alpha1.AudioStereoSpec{Codec: "aac", Bitrate: "160k"},
		ConvertLossless: &v1alpha1.AudioEncodeSpec{Codec: "flac", MaxChannels: 2}, Loudness: &v1alpha1.AudioLoudnessSpec{Target: -20}}
	lossless.Codec = "truehd"
	p, err := Build(file(900*mib, video("h264", 1920, 1080), surround, lossless), spec, Options{})
	// Neither the copied track nor the lossless result.
	if err != nil || summary(p) != "0:libx265 1:copy 1:aac 2:flac" || !slices.Equal(p.Unmeasured(), []int{2}) {
		t.Fatalf("%s, %v, %v", summary(p), p.Unmeasured(), err)
	}
	got := strings.Join(p.SourceLoudnessArgs("in", p.Unmeasured()), " ")
	if want := "[0:1]aresample=out_chlayout=stereo:rematrix_maxval=1,ebur128@t2=peak=true:framelog=quiet[m2] -map [m2]"; !strings.Contains(got, want) {
		t.Errorf("got %s", got)
	}
}
