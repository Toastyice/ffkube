package plan

import (
	"fmt"

	"github.com/Toastyice/ffkube/api/v1alpha1"
	"github.com/Toastyice/ffkube/internal/media"
)

// encoding is what an encoder block of the profile means for one video. Every
// encoder has its own file with a function that returns this.
type encoding struct {
	encoder string // for ffmpeg; "copy" keeps the stream as it is
	codec   string // expected in the result
	args    []string
	reason  string

	// pixelFormat is expected in the result. Empty means that it is not checked.
	pixelFormat string
	// unchanged means that every pixel must stay where it is: no crop to an even
	// size, no setfield, and the stored size instead of the one that is shown. An
	// encoder also needs -noautorotate in inputArgs, or ffmpeg turns the picture.
	unchanged bool
	// lossless means that the result must be proven to have the pixels of the source.
	lossless bool

	inputArgs  []string // for reading the source, before -i
	outputArgs []string // for the whole result, after those of the container
}

// size is in pixels.
type size struct{ width, height int }

// encodingFor uses the encoder block that is set. The video is that of the source;
// result and fps are the size and the frame rate of the result.
func encodingFor(spec *v1alpha1.VideoSpec, video media.Stream, to container, result size, fps float64, opt Options) (encoding, error) {
	width, _ := video.ShownSize()
	var enc encoding
	var err error
	switch {
	case spec.Copy != nil:
		return copyVideo(video, to)
	case spec.FFV1 != nil:
		return ffv1(video, opt.Threads)
	case spec.ProRes != nil:
		return prores(spec, video, opt.Threads)
	case spec.X265 != nil:
		enc = x265(spec.X265, width, spec.PixelFormat, opt.Threads)
	case spec.SVTAV1 != nil:
		enc = svtav1(spec.SVTAV1, width, fps, spec.PixelFormat, opt.Threads)
	case spec.X264 != nil:
		enc, err = x264(spec.X264, width, result, fps, spec.PixelFormat, opt.Threads)
	case spec.VP9 != nil:
		enc = vp9(spec.VP9, width, result, fps, spec.PixelFormat, opt.Threads)
	default:
		return encoding{}, fmt.Errorf("%w: the profile names no encoder", ErrUnsupported)
	}
	enc.pixelFormat = spec.PixelFormat
	return enc, err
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
