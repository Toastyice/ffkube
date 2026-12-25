package plan

import (
	"fmt"
	"math"
	"strconv"

	"github.com/Toastyice/ffkube/api/v1alpha1"
)

var vp9AQModes = map[v1alpha1.VP9AQMode]int{
	v1alpha1.VP9AQVariance:   1,
	v1alpha1.VP9AQComplexity: 2,
}

// More threads make libvpx print a warning.
const vp9MaxThreads = 16

// vp9 encodes in one pass. It needs the frame rate of the result, because the
// encoder counts the distance of keyframes in frames, and its size for the tiles.
func vp9(x *v1alpha1.VP9Spec, width int, result size, fps float64, pixelFormat string, threads int) encoding {
	crf := crfFor(x.CRF, width)
	args := []string{
		"-deadline", "good", "-cpu-used", strconv.Itoa(int(x.Speed)),
		// With a bitrate, crf would only be the best quality allowed.
		"-crf", strconv.Itoa(int(crf)), "-b:{n}", "0",
		"-pix_fmt", pixelFormat,
		// ffmpeg would take the cores of the node. Without row-mt, the encoder
		// uses only as many threads as the picture has tiles.
		"-threads:{n}", strconv.Itoa(min(max(threads, 1), vp9MaxThreads)), "-row-mt", "1",
		// In one pass the encoder does not use the frames it reads ahead, but it
		// keeps 25 of them in memory.
		"-lag-in-frames", "0",
		"-tile-columns", strconv.Itoa(vp9TileColumns(result.width)),
	}
	if x.KeyframeSeconds > 0 {
		args = append(args, "-g", strconv.Itoa(int(math.Round(float64(x.KeyframeSeconds)*fps))))
	}
	if x.TuneContent == v1alpha1.VP9TuneContentFilm {
		args = append(args, "-tune-content", "film")
	}
	if x.AQMode != "" {
		args = append(args, "-aq-mode", strconv.Itoa(vp9AQModes[x.AQMode]))
	}
	if x.Sharpness != 0 {
		args = append(args, "-sharpness", strconv.Itoa(int(x.Sharpness)))
	}
	return encoding{encoder: "libvpx-vp9", codec: "vp9", args: args, reason: fmt.Sprintf("crf %d for width %d", crf, width)}
}

// vp9TileColumns returns how often the picture is halved into columns that can be
// encoded and decoded side by side: 1 means 2 tiles, 2 means 4. It is the most that
// VP9 allows for the width, as a tile must be at least 256 pixels wide.
func vp9TileColumns(width int) int {
	blocks := (width + 63) / 64 // VP9 counts in blocks of 64 pixels
	n := 0
	for n < 6 && blocks>>(n+1) >= 4 {
		n++
	}
	return n
}
