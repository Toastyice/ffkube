package convert

import (
	"testing"

	"github.com/Toastyice/ffkube/internal/media"
)

// Not every HDR10 file names its colour range, but every encoder writes one.
func TestHDRRange(t *testing.T) {
	for _, c := range []struct {
		source, result string
		ok             bool
	}{
		{"tv", "tv", true},
		{"", "tv", true},
		{"unknown", "tv", true},
		{"tv", "", true},
		{"", "pc", false},
		{"tv", "pc", false},
		{"pc", "tv", false},
		{"pc", "", false},
	} {
		video := func(colours string) media.Stream {
			return media.Stream{Type: "video", Transfer: "smpte2084", Primaries: "bt2020", Matrix: "bt2020nc", Range: colours}
		}
		if err := checkHDR(video(c.source), video(c.result)); (err == nil) != c.ok {
			t.Errorf("range %q became %q: %v", c.source, c.result, err)
		}
	}
}
