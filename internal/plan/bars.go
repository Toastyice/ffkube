package plan

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/Toastyice/ffkube/api/v1alpha1"
	"github.com/Toastyice/ffkube/internal/media"
)

const (
	// Thinner bars, on both sides together, are not worth an unusual size.
	minBars = 16
	// Compression blurs the edge of the picture into the bar, in some frames more than in
	// others. That is no reason to encode a film again.
	blurredEdge = 4
)

// NeedsBars reports whether Build must know where the picture is.
func NeedsBars(info *media.Info, video media.Stream, spec *v1alpha1.TranscodeProfileSpec) bool {
	return spec.Video.BlackBars == v1alpha1.BlackBarsCrop && skipReason(info, video, spec) == ""
}

// pictureOf returns the part of the video that stays, with even numbers. It is all of it
// if there are no bars.
func pictureOf(s media.Stream, spec *v1alpha1.VideoSpec, maybeInterlaced bool) (area media.Area, cropped bool) {
	width, height := s.ShownSize()
	all := media.Area{Width: width, Height: height}
	if spec.BlackBars != v1alpha1.BlackBarsCrop || s.Picture == (media.Area{}) {
		return all, false
	}
	x, w := cropAxis(s.Picture.X, s.Picture.Width, width)
	y, h := cropAxis(s.Picture.Y, s.Picture.Height, height)
	if below := y % 4; maybeInterlaced && below != 0 {
		// Two lines share their colour, and every second line belongs to the other
		// half-picture. Starting in the middle of four lines would swap the colours of both.
		y, h = y-below, h+below
	}
	if w < width/3 || h < height/3 {
		return all, false // more likely a video with little to see than one with bars
	}
	area = media.Area{X: x, Y: y, Width: w, Height: h}
	return area, area != all
}

// cropAxis rather leaves a black line than cuts one of the picture.
func cropAxis(start, length, full int) (int, int) {
	end := min((start+length+1)/2*2, full)
	start = start / 2 * 2
	if full-(end-start) < minBars {
		return 0, full
	}
	return start, (end - start) / 2 * 2
}

// warnAboutSubtitles names those that contain their own place on the screen.
func (p *Plan) warnAboutSubtitles() {
	for _, o := range p.Outputs {
		if o.Copied() && slices.Contains([]string{"hdmv_pgs_subtitle", "dvd_subtitle", "dvb_subtitle", "ass", "ssa"}, o.Source.Codec) {
			p.Warning = append(p.Warning, fmt.Sprintf("%s was made for the picture with black bars, so some players may show it in the wrong place", Describe(o.Source)))
		}
	}
}

// Sides of a picture, by what cropdetect calls them.
var Sides = []string{"x1", "y1", "x2", "y2"}

// WatchBars returns the same plan, which also writes to files if there is something in the
// bars in any frame: one for each of Sides, whose name follows prefix. See HiddenPicture.
func (p *Plan) WatchBars(prefix string) *Plan {
	if !p.Cropped {
		return p
	}
	a := p.picture
	filter := p.Video().Source.PictureFilter()
	// ffmpeg's functions also accept the number itself, so half a pixel is added.
	for i, condition := range []string{
		fmt.Sprintf("less:value=%d.5", a.X-blurredEdge-1),
		fmt.Sprintf("less:value=%d.5", a.Y-blurredEdge-1),
		fmt.Sprintf("greater:value=%d.5", a.X+a.Width-1+blurredEdge),
		fmt.Sprintf("greater:value=%d.5", a.Y+a.Height-1+blurredEdge),
	} {
		filter += fmt.Sprintf(",metadata=mode=print:key=lavfi.cropdetect.%s:function=%s:file=%s", Sides[i], condition, escapeFilter(prefix+Sides[i]))
	}
	c := *p
	c.Outputs = slices.Clone(p.Outputs)
	args := slices.Clone(p.Outputs[0].Args)
	i := slices.Index(args, "-vf") + 1
	args[i] = filter + "," + args[i]
	c.Outputs[0].Args = args
	return &c
}

// HiddenPicture gets what WatchBars wrote for each side. If the bars were not black all
// the time, it returns the area that the whole video needs.
func (p *Plan) HiddenPicture(printed map[string]string) (area media.Area, found bool, err error) {
	a := p.picture
	side := map[string]int{"x1": a.X, "y1": a.Y, "x2": a.X + a.Width - 1, "y2": a.Y + a.Height - 1}
	for name, text := range printed {
		if text = strings.TrimSpace(text); text == "" {
			continue
		}
		// The last line has the area of all frames.
		_, value, _ := strings.Cut(text[strings.LastIndex(text, "\n")+1:], "=")
		if side[name], err = strconv.Atoi(value); err != nil {
			return area, false, fmt.Errorf("read where the picture is: %w", err)
		}
		found = true
	}
	return media.Area{X: side["x1"], Y: side["y1"], Width: side["x2"] - side["x1"] + 1, Height: side["y2"] - side["y1"] + 1}, found, nil
}
