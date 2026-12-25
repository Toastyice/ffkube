package plan

import (
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/Toastyice/ffkube/api/v1alpha1"
	"github.com/Toastyice/ffkube/internal/media"
)

// scan is what the pictures and the label of a video say together.
type scan struct {
	interlaced bool
	parity     string // which half-picture comes first, for ffmpeg
	film       bool   // was made from 24 pictures per second
	warning    string
}

// unchecked is used if the profile does not ask for a look at the pictures.
func unchecked(s media.Stream) scan {
	if !s.LabelledInterlaced() {
		return scan{}
	}
	return scan{warning: "the video is marked as interlaced; if that is true, set video.interlaced in the profile"}
}

// scanOf trusts the pictures more than the label. Fine patterns also look
// interlaced to ffmpeg. But in a real interlaced video it is always the same half
// that comes first, and in a false alarm it keeps changing.
func scanOf(s media.Stream) scan {
	const enough = 10 // frames
	f := s.Fields
	first, second, parity := f.TopFirst, f.BottomFirst, "tff"
	if second > first {
		first, second, parity = second, first, "bff"
	}
	steady := first >= enough && second*10 <= first
	switch {
	case steady && first > f.Progressive:
		// To get from 24 to 30 frames, one of five half-pictures is a repeat, top and
		// bottom in turn: each in 20 of 100 frames.
		film := f.RepeatedTop*100 >= 12*first && f.RepeatedBottom*100 >= 12*first
		return scan{interlaced: true, parity: parity, film: film}
	case s.LabelledInterlaced():
		whole := f.Progressive >= enough && first*10 <= f.Progressive
		falseAlarm := second >= enough && second*4 >= first
		if whole || falseAlarm {
			return scan{} // a film in a TV recording, for example
		}
		return scan{interlaced: true, parity: "auto"}
	case steady && first*4 > f.Progressive:
		return scan{warning: fmt.Sprintf("parts of the video look interlaced (%d of %d frames), but it is converted as it is",
			first, first+f.Progressive)}
	}
	return scan{}
}

// deinterlace returns the ffmpeg filters, and how many frames come out for each
// one that goes in.
func (s scan) deinterlace(spec *v1alpha1.DeinterlaceSpec) (filters string, frames float64) {
	d := v1alpha1.DeinterlaceSpec{Filter: v1alpha1.DeinterlaceBwdif}
	if spec != nil {
		d = *spec
	}
	same, double := "send_frame", "send_field"
	if d.Filter == v1alpha1.DeinterlaceW3fdif || d.Filter == v1alpha1.DeinterlaceEstdif {
		same, double = "frame", "field" // other names for the same
	}
	filter := func(mode, which string) string {
		return fmt.Sprintf("%s=mode=%s:deint=%s:parity=%s", d.Filter, mode, which, s.parity)
	}
	switch d.Output {
	case v1alpha1.DeinterlaceDoubleRate:
		return filter(double, "all"), 2
	case v1alpha1.DeinterlaceRestoreFilm:
		// Joins the halves that belong together, repairs the few frames where that
		// fails, for example at a cut, and removes the repeated one of every five.
		return "fieldmatch=order=" + s.parity + ":combmatch=full," + filter(same, "interlaced") + ",decimate", 0.8
	}
	return filter(same, "all"), 1
}

// ntscRate reports whether a video has the 29.97 frames per second that film was
// stretched to.
func ntscRate(s media.Stream) bool { return math.Abs(frameRate(s)-29.97) < 0.1 }

// frameRate is in frames per second, or 0 if the file does not say.
func frameRate(s media.Stream) float64 {
	a, b, _ := strings.Cut(s.AvgFrameRate, "/")
	x, err1 := strconv.ParseFloat(a, 64)
	y, err2 := strconv.ParseFloat(b, 64)
	if err1 != nil || err2 != nil || x <= 0 || y <= 0 {
		return 0
	}
	return x / y
}
