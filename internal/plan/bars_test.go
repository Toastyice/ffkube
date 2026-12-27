package plan

import (
	"errors"
	"strings"
	"testing"

	"github.com/Toastyice/ffkube/api/v1alpha1"
	"github.com/Toastyice/ffkube/internal/media"
)

func cropping(t *testing.T) *v1alpha1.TranscodeProfileSpec {
	spec := load(t, "anime-h265")
	spec.Video.BlackBars = v1alpha1.BlackBarsCrop
	return spec
}

func TestBlackBars(t *testing.T) {
	for _, tc := range []struct {
		name          string
		width, height int
		picture       media.Area
		want          string // the filter
	}{
		{"wide film", 1920, 1080, media.Area{X: 0, Y: 140, Width: 1920, Height: 800}, "crop=1920:800:0:140"},
		{"old series", 1920, 1080, media.Area{X: 240, Y: 0, Width: 1440, Height: 1080}, "crop=1440:1080:240:0"},
		{"bars all around", 1920, 1080, media.Area{X: 240, Y: 100, Width: 1440, Height: 880}, "crop=1440:880:240:100"},
		{"odd edges keep every line", 1920, 1080, media.Area{X: 0, Y: 139, Width: 1920, Height: 800}, "crop=1920:802:0:138"},
		{"odd height", 1920, 1080, media.Area{X: 0, Y: 140, Width: 1920, Height: 801}, "crop=1920:802:0:140"},
		{"odd video", 1921, 1081, media.Area{X: 0, Y: 141, Width: 1921, Height: 940}, "crop=1921:940:0:140,crop=trunc(iw/2)*2:trunc(ih/2)*2:0:0"},
		{"only at the bottom", 1920, 1080, media.Area{X: 0, Y: 0, Width: 1920, Height: 1040}, "crop=1920:1040:0:0"},
		{"thin bars", 1920, 1080, media.Area{X: 4, Y: 4, Width: 1912, Height: 1072}, ""},
		{"thin at the sides", 1920, 1080, media.Area{X: 4, Y: 140, Width: 1912, Height: 800}, "crop=1920:800:0:140"},
		{"no bars", 1920, 1080, media.Area{X: 0, Y: 0, Width: 1920, Height: 1080}, ""},
		{"everything is black", 1920, 1080, media.Area{}, ""},
		{"only a line of text", 1920, 1080, media.Area{X: 0, Y: 900, Width: 1920, Height: 100}, ""},
		{"only a small logo", 1920, 1080, media.Area{X: 900, Y: 500, Width: 100, Height: 100}, ""},
	} {
		v := video("h264", tc.width, tc.height)
		v.Picture = tc.picture
		spec := cropping(t)
		p, err := Build(file(900*mib, v), spec, Options{})
		if err != nil {
			t.Fatal(err)
		}
		got := arg(p, "-vf")
		if got != tc.want || p.Cropped != (tc.want != "") {
			t.Errorf("%s: got %q, want %q", tc.name, got, tc.want)
		}
		spec.Video.BlackBars = v1alpha1.BlackBarsKeep
		if p, err := Build(file(900*mib, v), spec, Options{}); err != nil || p.Cropped {
			t.Errorf("%s: cut off with Keep, %v", tc.name, err)
		}
	}

	// The size counts after the bars are gone.
	v := video("h264", 3840, 2160)
	v.Picture = media.Area{X: 480, Y: 0, Width: 2880, Height: 2160}
	spec := cropping(t)
	spec.Video.MaxWidth = 1920
	p, err := Build(file(900*mib, v), spec, Options{})
	if err != nil || arg(p, "-vf") != "crop=2880:2160:480:0,scale=1920:-2" || p.Width != 1920 || p.Height != 1440 {
		t.Errorf("%q, %dx%d, %v", arg(p, "-vf"), p.Width, p.Height, err)
	}
	spec.Video.MaxWidth = 2880
	if p, err = Build(file(900*mib, v), spec, Options{}); err != nil || p.Scaled {
		t.Errorf("scaled although it is narrow enough: %v", err)
	}
}

// The two half-pictures must keep their own colours, which repeat every four lines.
func TestBlackBarsOfInterlaced(t *testing.T) {
	picture := media.Area{X: 0, Y: 70, Width: 720, Height: 436}
	for name, tc := range map[string]struct {
		order    string
		handling v1alpha1.InterlacedPolicy
		fields   media.Fields
		want     string
	}{
		"stays interlaced":  {"tt", v1alpha1.InterlacedIgnore, media.Fields{}, "crop=720:438:0:68"},
		"partly interlaced": {"progressive", v1alpha1.InterlacedDeinterlace, media.Fields{TopFirst: 30, Progressive: 70}, "crop=720:438:0:68,setfield=prog"},
		"progressive":       {"progressive", v1alpha1.InterlacedIgnore, media.Fields{}, "crop=720:436:0:70"},
		"only marked":       {"tt", v1alpha1.InterlacedDeinterlace, media.Fields{Progressive: 100}, "crop=720:436:0:70,setfield=prog"},
	} {
		v := video("mpeg2video", 720, 576)
		v.Picture, v.FieldOrder, v.Fields = picture, tc.order, tc.fields
		spec := cropping(t)
		spec.Video.Interlaced = tc.handling
		p, err := Build(file(900*mib, v), spec, Options{})
		if err != nil {
			t.Fatal(err)
		}
		if got := arg(p, "-vf"); got != tc.want {
			t.Errorf("%s: got %q, want %q", name, got, tc.want)
		}
	}
}

func TestBlackBarsWarnAboutSubtitles(t *testing.T) {
	v := video("h264", 1920, 1080)
	for cropped, area := range map[bool]media.Area{true: {X: 0, Y: 140, Width: 1920, Height: 800}, false: {X: 0, Y: 0, Width: 1920, Height: 1080}} {
		v.Picture = area
		p, err := Build(file(900*mib, v, track("audio", "aac", "jpn"), track("subtitle", "subrip", "eng"), track("subtitle", "hdmv_pgs_subtitle", "eng")), cropping(t), Options{})
		if err != nil {
			t.Fatal(err)
		}
		if got := strings.Join(p.Warning, "|"); strings.Contains(got, "#3 subtitle") != cropped || strings.Contains(got, "#2") {
			t.Errorf("cropped %v: %q", cropped, got)
		}
	}
}

func TestHiddenPicture(t *testing.T) {
	v := video("h264", 1920, 1080)
	v.Picture = media.Area{X: 0, Y: 140, Width: 1920, Height: 800}
	p, err := Build(file(900*mib, v), cropping(t), Options{})
	if err != nil {
		t.Fatal(err)
	}
	watching := arg(p.WatchBars("/tmp/a:b."), "-vf")
	for _, want := range []string{"y1:function=less:value=135.5", "y2:function=greater:value=943.5", "x1:function=less:value=-5.5", "file=" + escapeFilter("/tmp/a:b.y2") + ","} {
		if !strings.Contains(watching, want) {
			t.Errorf("%s is not in %s", want, watching)
		}
	}
	if !strings.HasSuffix(watching, ",crop=1920:800:0:140") || strings.Contains(arg(p, "-vf"), "cropdetect") {
		t.Errorf("filters %s", watching)
	}
	if _, found, err := p.HiddenPicture(map[string]string{"x1": "", "y1": "", "x2": "", "y2": "\n"}); found || err != nil {
		t.Errorf("found %v, %v", found, err)
	}
	const lines = "frame:7    pts:7       pts_time:0.2\nlavfi.cropdetect.y2=950\nframe:8    pts:8       pts_time:0.3\nlavfi.cropdetect.y2=1001\n"
	area, found, err := p.HiddenPicture(map[string]string{"x1": "", "y1": "", "x2": "", "y2": lines})
	if want := (media.Area{X: 0, Y: 140, Width: 1920, Height: 862}); !found || err != nil || area != want {
		t.Errorf("got %+v, %v, %v", area, found, err)
	}
	if _, _, err := p.HiddenPicture(map[string]string{"y1": "nonsense"}); err == nil || errors.Is(err, ErrUnsupported) {
		t.Errorf("got %v", err)
	}
}

func TestNeedsBars(t *testing.T) {
	v := video("hevc", 1920, 1080)
	small, large := file(10*mib, v), file(900*mib, v)
	spec := cropping(t)
	if NeedsBars(small, v, spec) || !NeedsBars(large, v, spec) {
		t.Error("it must look only at files that are converted")
	}
	spec.Video.BlackBars = ""
	if NeedsBars(large, v, spec) {
		t.Error("it looks although the bars stay")
	}
}

// Level 4.0 allows 4 reference frames for 1920x1080, and 5 for 1920x800.
func TestLevelCountsWithoutBars(t *testing.T) {
	spec := load(t, "example-h264")
	spec.Video.BlackBars = v1alpha1.BlackBarsCrop
	spec.Video.X264.Level, spec.Video.X264.Refs = "4.0", 16
	v := video("hevc", 1920, 1080)
	v.Picture = media.Area{X: 0, Y: 140, Width: 1920, Height: 800}
	p, err := Build(file(900*mib, v), spec, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(p.Outputs[0].Args, " ") + p.Outputs[0].Reason; !strings.Contains(got, "5 refs for level 4.0") {
		t.Errorf("got %s", got)
	}
}
