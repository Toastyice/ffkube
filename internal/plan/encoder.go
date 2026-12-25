package plan

import (
	"fmt"

	"github.com/Toastyice/ffkube/api/v1alpha1"
)

// encoding is what an encoder block of the profile means for one video. Every
// encoder has its own file with a function that returns this.
type encoding struct {
	encoder string // for ffmpeg
	codec   string // expected in the result
	args    []string
	reason  string
}

// size is in pixels.
type size struct{ width, height int }

// encodingFor uses the encoder block that is set. The width is that of the
// source; result and fps are the size and the frame rate of the result.
func encodingFor(spec *v1alpha1.VideoSpec, width int, result size, fps float64, opt Options) (encoding, error) {
	switch {
	case spec.X265 != nil:
		return x265(spec.X265, width, spec.PixelFormat, opt.Threads), nil
	case spec.SVTAV1 != nil:
		return svtav1(spec.SVTAV1, width, fps, spec.PixelFormat, opt.Threads), nil
	case spec.X264 != nil:
		return x264(spec.X264, width, result, fps, spec.PixelFormat, opt.Threads)
	case spec.VP9 != nil:
		return vp9(spec.VP9, width, result, fps, spec.PixelFormat, opt.Threads), nil
	}
	return encoding{}, fmt.Errorf("%w: the profile names no encoder", ErrUnsupported)
}

// resultSize is the size that a video of this size gets. The encoders need even
// numbers, and wider videos than maxWidth are scaled down; 0 means no limit.
func resultSize(width, height, maxWidth int) (result size, scaled bool) {
	if maxWidth > 0 && width > maxWidth {
		// The nearest even height, like scale=N:-2.
		return size{maxWidth, (maxWidth*height + width) / (2 * width) * 2}, true
	}
	return size{width / 2 * 2, height / 2 * 2}, false
}

// crfFor returns the value of the first rule that matches. The last one matches
// every width.
func crfFor(rules []v1alpha1.CRFRule, width int) int32 {
	for _, r := range rules {
		if width >= int(r.MinWidth) {
			return r.Value
		}
	}
	return rules[len(rules)-1].Value
}
