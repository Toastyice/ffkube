package media

import (
	"slices"
	"strconv"
	"strings"
)

// HDR10 is what Stream.HDR returns for plain HDR10: one set of brightness data
// for the whole video.
const HDR10 = "HDR10"

// HDR names the kind of high dynamic range video, or is empty.
func (s Stream) HDR() string {
	dynamic := ""
	for _, d := range slices.Concat(s.SideData, s.FrameData) {
		switch {
		case d.Type == "DOVI configuration record" || strings.HasPrefix(d.Type, "Dolby Vision"):
			return "Dolby Vision"
		case strings.HasPrefix(d.Type, "HDR Dynamic Metadata") && strings.Contains(d.Type, "HDR10+"):
			dynamic = "HDR10+"
		case strings.HasPrefix(d.Type, "HDR Dynamic Metadata") && dynamic == "":
			dynamic = "HDR with dynamic metadata"
		}
	}
	switch {
	case slices.Contains([]string{"dvh1", "dvhe", "dva1", "dvav", "dav1"}, s.CodecTag):
		return "Dolby Vision"
	case dynamic != "":
		return dynamic
	case s.Transfer == "smpte2084":
		return HDR10
	case s.Transfer == "arib-std-b67":
		return "HLG"
	}
	return ""
}

// MasteringDisplay describes the screen that an HDR10 video was made on: x and
// y of red, green, blue and white, then the lowest and highest brightness. It
// is nil if the video does not say so completely.
func (s Stream) MasteringDisplay() []float64 {
	for _, d := range slices.Concat(s.FrameData, s.SideData) {
		if d.Type != "Mastering display metadata" {
			continue
		}
		var values []float64
		for _, text := range []string{d.RedX, d.RedY, d.GreenX, d.GreenY, d.BlueX, d.BlueY, d.WhiteX, d.WhiteY, d.MinLuminance, d.MaxLuminance} {
			v, ok := fraction(text)
			if !ok {
				return nil
			}
			values = append(values, v)
		}
		return values
	}
	return nil
}

// LightLevel is the brightest pixel and the brightest average of a frame. Both
// are 0 if the video does not say so.
func (s Stream) LightLevel() (content, average int) {
	for _, d := range slices.Concat(s.FrameData, s.SideData) {
		if d.Type == "Content light level metadata" {
			return d.MaxContent, d.MaxAverage
		}
	}
	return 0, 0
}

// fraction reads "34000/50000".
func fraction(s string) (float64, bool) {
	a, b, _ := strings.Cut(s, "/")
	x, err1 := strconv.ParseFloat(a, 64)
	y, err2 := strconv.ParseFloat(b, 64)
	if err1 != nil || err2 != nil || y == 0 {
		return 0, false
	}
	return x / y, true
}
