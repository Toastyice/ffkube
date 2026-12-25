package plan

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/Toastyice/ffkube/api/v1alpha1"
)

var x265AQModes = map[v1alpha1.X265AQMode]int{
	v1alpha1.X265AQDisabled:         0,
	v1alpha1.X265AQVariance:         1,
	v1alpha1.X265AQAutoVariance:     2,
	v1alpha1.X265AQAutoVarianceDark: 3,
	v1alpha1.X265AQAutoVarianceEdge: 4,
}

func x265(x *v1alpha1.X265Spec, width int, pixelFormat string, threads int) encoding {
	profile := "main"
	if pixelFormat == "yuv420p10le" {
		profile = "main10"
	}
	args := []string{"-preset", x.Preset}
	if x.Tune != "" {
		args = append(args, "-tune", x.Tune)
	}
	crf := crfFor(x.CRF, width)
	args = append(args, "-crf", strconv.Itoa(int(crf)), "-pix_fmt", pixelFormat, "-profile:v", profile,
		"-x265-params", strings.Join(x265Params(x, threads), ":"))
	return encoding{encoder: "libx265", codec: "hevc", args: args, reason: fmt.Sprintf("crf %d for width %d", crf, width)}
}

// x265Params returns the options that ffmpeg passes on without knowing them.
// They win over preset and tune.
func x265Params(x *v1alpha1.X265Spec, threads int) []string {
	// Left to itself, x265 creates no thread pool at all in a container, because
	// it may not read the NUMA layout there, and then encodes much slower.
	params := []string{"log-level=error", fmt.Sprintf("pools=%d", max(threads, 1))}
	add := func(name string, value any) { params = append(params, fmt.Sprintf("%s=%v", name, value)) }
	onOff := func(name string, on *bool) {
		if on != nil && *on {
			add(name, 1)
		} else if on != nil {
			add(name, 0)
		}
	}
	if x.AQMode != "" {
		add("aq-mode", x265AQModes[x.AQMode])
	}
	if x.AQStrength != "" {
		add("aq-strength", x.AQStrength)
	}
	if x.PsyRd != "" {
		add("psy-rd", x.PsyRd)
	}
	if x.PsyRdoq != "" {
		add("psy-rdoq", x.PsyRdoq)
	}
	if d := x.Deblock; d != nil {
		// A colon would end the option.
		add("deblock", fmt.Sprintf("%d,%d", d.TC, d.Beta))
	}
	onOff("sao", x.SAO)
	onOff("strong-intra-smoothing", x.StrongIntraSmoothing)
	if x.BFrames != nil {
		add("bframes", *x.BFrames)
	}
	return params
}
