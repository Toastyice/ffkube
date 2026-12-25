package plan

import (
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/Toastyice/ffkube/api/v1alpha1"
)

var x264AQModes = map[v1alpha1.X264AQMode]int{
	v1alpha1.X264AQDisabled:         0,
	v1alpha1.X264AQVariance:         1,
	v1alpha1.X264AQAutoVariance:     2,
	v1alpha1.X264AQAutoVarianceDark: 3,
}

// x264Levels has the limits of each level that a profile can name, from table
// A-1 of the H.264 standard. All are counted in blocks of 16x16 pixels.
var x264Levels = map[string]struct {
	perSecond int // blocks to decode in a second
	frame     int // blocks of one picture
	buffer    int // blocks of all pictures that the player must remember
}{
	"3.0": {40500, 1620, 8100},
	"3.1": {108000, 3600, 18000},
	"3.2": {216000, 5120, 20480},
	"4.0": {245760, 8192, 32768},
	"4.1": {245760, 8192, 32768},
	"4.2": {522240, 8704, 34816},
}

// x264 needs the size and the frame rate of the result: the encoder counts the
// distance of keyframes in frames, and a level limits both.
func x264(x *v1alpha1.X264Spec, sourceWidth int, result size, fps float64, pixelFormat string, threads int) (encoding, error) {
	crf := crfFor(x.CRF, sourceWidth)
	reason := fmt.Sprintf("crf %d for width %d", crf, sourceWidth)
	refs, err := x264Refs(x, result, fps)
	if err != nil {
		return encoding{}, err
	}
	if refs != x.Refs {
		reason += fmt.Sprintf(", %d refs for level %s", refs, x.Level)
	}

	args := []string{"-preset", x.Preset}
	if x.Tune != "" {
		args = append(args, "-tune", x.Tune)
	}
	args = append(args, "-crf", strconv.Itoa(int(crf)), "-pix_fmt", pixelFormat)
	if x.Profile != "" {
		args = append(args, "-profile:v", x.Profile)
	}
	if x.Level != "" {
		args = append(args, "-level:v", x.Level)
	}
	if x.KeyframeSeconds > 0 {
		args = append(args, "-g:v", strconv.Itoa(int(math.Round(float64(x.KeyframeSeconds)*fps))))
	}
	args = append(args, "-x264-params", strings.Join(x264Params(x, refs, threads), ":"))
	return encoding{encoder: "libx264", codec: "h264", args: args, reason: reason}, nil
}

// x264Refs returns how many refs the encoder gets; 0 leaves it to the preset. A
// video that does not fit the level of the profile is refused: x264 would only
// print a message, and write a file that the device may not play.
func x264Refs(x *v1alpha1.X264Spec, result size, fps float64) (int32, error) {
	limit, ok := x264Levels[x.Level]
	if !ok {
		return x.Refs, nil
	}
	wide, high := (result.width+15)/16, (result.height+15)/16
	blocks := wide * high
	// A level also limits each side, so that a picture cannot be one long line.
	if blocks > limit.frame || wide*wide > 8*limit.frame || high*high > 8*limit.frame {
		return 0, fmt.Errorf("%w: a video of %dx%d is too large for level %s of the profile; a lower video.maxWidth would help",
			ErrUnsupported, result.width, result.height, x.Level)
	}
	if rate := float64(blocks) * fps; rate > float64(limit.perSecond) {
		return 0, fmt.Errorf("%w: a video of %dx%d with %.4g pictures per second is too much for level %s of the profile",
			ErrUnsupported, result.width, result.height, fps, x.Level)
	}
	// Without refs in the profile, ffmpeg lowers those of the preset by itself.
	return min(x.Refs, int32(limit.buffer/blocks)), nil
}

// x264Params returns the options that ffmpeg passes on without knowing them.
// They win over preset, tune and profile.
func x264Params(x *v1alpha1.X264Spec, refs int32, threads int) []string {
	// Left to itself, x264 counts the cores of the node, not those the container
	// may use. It takes one and a half threads per core, so this does the same.
	params := []string{fmt.Sprintf("threads=%d", max(threads*3/2, 1))}
	add := func(name string, value any) { params = append(params, fmt.Sprintf("%s=%v", name, value)) }
	if x.AQMode != "" {
		add("aq-mode", x264AQModes[x.AQMode])
	}
	if x.AQStrength != "" {
		add("aq-strength", x.AQStrength)
	}
	if p := x.PsyRd; p != nil {
		// A colon would end the option. Both numbers must be given: with only
		// the first, x264 sets the second to 0, also if the tune had set it.
		add("psy-rd", p.RD+","+p.Trellis)
	}
	if d := x.Deblock; d != nil {
		add("deblock", fmt.Sprintf("%d,%d", d.Alpha, d.Beta))
	}
	if x.BFrames != nil {
		add("bframes", *x.BFrames)
	}
	if refs > 0 {
		add("ref", refs)
	}
	return params
}
