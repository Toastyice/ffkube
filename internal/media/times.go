package media

import (
	"math"
	"strings"
	"time"
)

// addTime notes when a packet is shown. Packets and Times must already count it.
func (t *Track) addTime(pts time.Duration, known, video, hidden bool) {
	if hidden {
		t.Hidden++
	}
	if !known {
		t.NoTime++
		return
	}
	if shown := t.Packets - t.Hidden - t.NoTime; !hidden && (shown == 1 || pts < t.Shown) {
		t.Shown = pts
	}
	if !video {
		return
	}
	if len(t.Times) == 0 {
		t.base = pts
	}
	units := (pts - t.base) / timeUnit
	if units > math.MaxInt32 || units < math.MinInt32 { // 59 hours
		t.NoTime++
		return
	}
	t.Times = append(t.Times, int32(units))
}

// BeforeFirst counts the packets that are shown before the first one of the file.
func (t Track) BeforeFirst() int64 {
	n := int64(0)
	for _, at := range t.Times {
		if at < 0 {
			n++
		}
	}
	return n
}

// SameTimes reports whether all packets of two videos are shown at the same time after
// the first one. If not, it returns the first that is not. Formats round differently,
// so a small difference is allowed.
func (t Track) SameTimes(other Track, allowed time.Duration) (packet int, same bool) {
	for i := range min(len(t.Times), len(other.Times)) {
		// As 64 bits, because the difference of two times may need more than 32.
		if d := time.Duration(int64(t.Times[i])-int64(other.Times[i])) * timeUnit; d > allowed || d < -allowed {
			return i, false
		}
	}
	return min(len(t.Times), len(other.Times)), len(t.Times) == len(other.Times)
}

// DolbyVision is what the header of a file says about it.
type DolbyVision struct {
	Profile          int `json:"dv_profile"`
	Level            int `json:"dv_level"`
	Metadata         int `json:"rpu_present_flag"`
	EnhancementLayer int `json:"el_present_flag"`
	BaseLayer        int `json:"bl_present_flag"`
	// Compatible says what a player without Dolby Vision sees, such as 1 for HDR10.
	Compatible int `json:"dv_bl_signal_compatibility_id"`
}

// DolbyVision returns nil if the header does not mention it.
func (s Stream) DolbyVision() *DolbyVision {
	for _, d := range s.SideData {
		if d.Type == "DOVI configuration record" {
			return &d.DolbyVision
		}
	}
	return nil
}

// Has reports whether the header or the first frames have this kind of extra data.
func (s Stream) Has(sideData string) bool {
	for _, list := range [][]SideData{s.SideData, s.FrameData} {
		for _, d := range list {
			if d.Type == sideData {
				return true
			}
		}
	}
	return false
}

// Transparent reports whether a VP8 or VP9 video has a second picture that says how
// transparent each pixel is.
func (s Stream) Transparent() bool {
	for k, v := range s.Tags {
		if strings.EqualFold(k, "alpha_mode") {
			return v != "0"
		}
	}
	return false
}
