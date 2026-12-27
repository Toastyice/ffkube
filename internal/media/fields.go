package media

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Fields says how many of the sampled frames look like two half-pictures from
// different moments, by which half comes first, and how many look like one picture.
// Frames without motion count as neither. The last two count half-pictures that
// repeat the one before.
type Fields struct{ TopFirst, BottomFirst, Progressive, RepeatedTop, RepeatedBottom int }

// LabelledInterlaced is what the file says. Labels are often wrong, in both
// directions.
func (s Stream) LabelledInterlaced() bool {
	return slices.Contains([]string{"tt", "bb", "tb", "bt"}, s.FieldOrder)
}

const (
	fieldSpots  = 8
	fieldFrames = 50 // per spot
	// The low first number also finds interlaced video with little motion, but takes
	// fine patterns for it, see scanOf in the plan. The others are for noisy video.
	fieldFilter = "idet=intl_thres=1.04:prog_thres=1.5:rep_thres=1.5,metadata=mode=print:file=-"
)

// CountFields decodes a few seconds, spread over the file.
func (p Prober) CountFields(ctx context.Context, info *Info, s Stream) (Fields, error) {
	var sum Fields
	if s.Height > 1088 {
		return sum, nil // no interlaced format is larger than 1080 lines
	}
	spots, frames := fieldSpots, fieldFrames
	if info.Duration < time.Minute {
		spots, frames = 1, fieldSpots*fieldFrames
	}
	for i := range spots {
		args := []string{"-v", "error", "-nostdin", "-protocol_whitelist", "file"}
		if spots > 1 {
			at := info.Duration * time.Duration(2*i+1) / time.Duration(2*spots)
			// The nearest keyframe is good enough, and saves decoding up to the
			// exact place.
			args = append(args, "-noaccurate_seek", "-ss", strconv.FormatFloat(at.Seconds(), 'f', 3, 64))
		}
		out, _, err := output(ctx, p.FFmpeg, append(args, "-i", "file:"+info.Path, "-map", "0:"+strconv.Itoa(s.Index),
			"-frames:v", strconv.Itoa(frames), "-vf", fieldFilter, "-f", "null", "-")...)
		if err != nil {
			return Fields{}, err
		}
		f := readFields(string(out))
		sum.TopFirst += f.TopFirst
		sum.BottomFirst += f.BottomFirst
		sum.Progressive += f.Progressive
		sum.RepeatedTop += f.RepeatedTop
		sum.RepeatedBottom += f.RepeatedBottom
	}
	return sum, nil
}

// readFields returns the last counts. ffmpeg prints running totals after every
// frame.
func readFields(text string) Fields {
	var f Fields
	for line := range strings.Lines(text) {
		name, value, _ := strings.Cut(strings.TrimSpace(line), "=")
		n, _ := strconv.ParseFloat(value, 64)
		switch name {
		case "lavfi.idet.multiple.tff":
			f.TopFirst = int(n)
		case "lavfi.idet.multiple.bff":
			f.BottomFirst = int(n)
		case "lavfi.idet.multiple.progressive":
			f.Progressive = int(n)
		case "lavfi.idet.repeated.top":
			f.RepeatedTop = int(n)
		case "lavfi.idet.repeated.bottom":
			f.RepeatedBottom = int(n)
		}
	}
	return f
}
