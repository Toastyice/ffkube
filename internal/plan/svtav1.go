package plan

import (
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/Toastyice/ffkube/api/v1alpha1"
)

var svtav1Tunes = map[v1alpha1.SVTAV1Tune]int{
	v1alpha1.SVTAV1TuneVQ:   0,
	v1alpha1.SVTAV1TunePSNR: 1,
	v1alpha1.SVTAV1TuneSSIM: 2,
}

// svtav1 needs the frame rate of the result, because the encoder counts the
// distance of keyframes in frames.
func svtav1(x *v1alpha1.SVTAV1Spec, width int, fps float64, pixelFormat string, threads int) encoding {
	crf := crfFor(x.CRF, width)
	args := []string{"-preset", strconv.Itoa(int(x.Preset)), "-crf", strconv.Itoa(int(crf)), "-pix_fmt", pixelFormat}
	if x.KeyframeSeconds > 0 {
		args = append(args, "-g", strconv.Itoa(int(math.Round(float64(x.KeyframeSeconds)*fps))))
	}
	args = append(args, "-svtav1-params", strings.Join(svtav1Params(x, threads), ":"))
	return encoding{encoder: "libsvtav1", codec: "av1", args: args, reason: fmt.Sprintf("crf %d for width %d", crf, width)}
}

// svtav1Params returns the options that ffmpeg passes on without knowing them.
func svtav1Params(x *v1alpha1.SVTAV1Spec, threads int) []string {
	params := []string{fmt.Sprintf("lp=%d", parallelism(threads))}
	add := func(name string, value any) { params = append(params, fmt.Sprintf("%s=%v", name, value)) }
	if x.Tune != "" {
		add("tune", svtav1Tunes[x.Tune])
	}
	if g := x.FilmGrain; g != nil {
		add("film-grain", g.Level)
		if g.Denoise {
			add("film-grain-denoise", 1)
		}
	}
	if x.VarianceBoost != 0 {
		add("enable-variance-boost", 1)
		add("variance-boost-strength", x.VarianceBoost)
	}
	if x.LuminanceBias != 0 {
		add("luminance-qp-bias", x.LuminanceBias)
	}
	if x.ACBias != "" {
		add("ac-bias", x.ACBias)
	}
	if x.Sharpness != 0 {
		add("sharpness", x.Sharpness)
	}
	if x.FastDecode != 0 {
		add("fast-decode", x.FastDecode)
	}
	return params
}

// parallelism is a level from 1 to 6, not a number of threads. Left to itself, the
// encoder chooses it from the cores of the node, not from those the container may
// use. Each level needs more memory, but none changes the picture.
func parallelism(threads int) int {
	switch {
	case threads <= 1:
		return 1
	case threads <= 2:
		return 2
	case threads <= 4:
		return 3
	case threads <= 8:
		return 4
	case threads <= 16:
		return 5
	}
	return 6
}
