package media

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Area is a part of the picture that is shown, in pixels. The zero value means that
// nobody knows.
type Area struct{ X, Y, Width, Height int }

// Union returns the smallest area with both.
func (a Area) Union(b Area) Area {
	if a == (Area{}) {
		return b
	} else if b == (Area{}) {
		return a
	}
	x, y := min(a.X, b.X), min(a.Y, b.Y)
	return Area{x, y, max(a.X+a.Width, b.X+b.Width) - x, max(a.Y+a.Height, b.Y+b.Height) - y}
}

// pictureSpots is how many places of a video FindPicture looks at. Another scene shows
// more than another frame of the same one, so it takes only one frame of each.
const pictureSpots = 100

// PictureFilter finds the area inside of black bars, for all frames so far. A line belongs to
// the picture if it is on average a little brighter than black: a short line of text in a
// bar is enough, normal noise is not. If in doubt, a bar stays.
func (s Stream) PictureFilter() string {
	black := 16.0
	if s.Range == "pc" || strings.HasPrefix(s.PixelFormat, "yuvj") || strings.Contains(s.PixelFormat, "rgb") || strings.Contains(s.PixelFormat, "bgr") || strings.Contains(s.PixelFormat, "gbr") {
		black = 0
	}
	return fmt.Sprintf("cropdetect=limit=%.4f:skip=0:reset=0", (black+3)/255)
}

// FindPicture looks for black bars. The area can be too small, if the picture is larger or
// brighter at a moment that was not looked at. It is empty if everything was black.
func (p Prober) FindPicture(ctx context.Context, info *Info, s Stream) (Area, error) {
	filter := s.PictureFilter() + ",metadata=mode=print:file=-"
	look := func(before, after []string) (Area, error) {
		args := append([]string{"-v", "error", "-nostdin", "-protocol_whitelist", "file"}, before...)
		args = append(args, "-i", "file:"+info.Path, "-map", "0:"+strconv.Itoa(s.Index))
		out, _, err := output(ctx, p.FFmpeg, append(append(args, after...), "-vf", filter, "-f", "null", "-")...)
		return readPicture(string(out)), err
	}
	if info.Duration < time.Minute {
		return look(nil, []string{"-frames:v", "2000"})
	}
	var all Area
	for i := range pictureSpots {
		at := info.Duration * time.Duration(2*i+1) / (2 * pictureSpots)
		a, err := look([]string{"-noaccurate_seek", "-ss", strconv.FormatFloat(at.Seconds(), 'f', 3, 64)}, []string{"-frames:v", "1"})
		if err != nil {
			return Area{}, err
		}
		all = all.Union(a)
	}
	return all, nil
}

// readPicture returns the last area. ffmpeg prints the one of all frames so far after
// each frame.
func readPicture(text string) Area {
	last := map[string]int{}
	for line := range strings.Lines(text) {
		if name, ok := strings.CutPrefix(strings.TrimSpace(line), "lavfi.cropdetect."); ok {
			name, value, _ := strings.Cut(name, "=")
			if n, err := strconv.Atoi(value); err == nil {
				last[name] = n
			}
		}
	}
	a := Area{last["x1"], last["y1"], last["x2"] - last["x1"] + 1, last["y2"] - last["y1"] + 1}
	if len(last) == 0 || a.Width <= 0 || a.Height <= 0 {
		return Area{}
	}
	return a
}
