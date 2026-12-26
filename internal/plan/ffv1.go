package plan

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/Toastyice/ffkube/internal/media"
)

// FFV1Formats are the pixel formats that FFV1 stores as they are. Each one is
// converted and compared in a test. ffmpeg would silently change others into one that
// FFV1 knows; for some of them, that changes the colours.
var FFV1Formats = []string{
	"yuv420p", "yuv422p", "yuv444p", "yuv411p", "yuv440p", "yuva420p", "yuva422p", "yuva444p",
	"yuvj420p", "yuvj422p", "yuvj444p", // with the full colour range
	"yuv420p10le", "yuv422p10le", "yuv444p10le", "yuva422p10le", "yuva444p10le",
	"yuv420p12le", "yuv422p12le", "yuv444p12le", "yuva444p12le",
	"yuv420p16le", "yuv422p16le", "yuv444p16le",
	"gray", "gray10le", "gray12le", "gray16le",
	"gbrp10le", "gbrp12le", "gbrp16le", "bgra",
}

// LogLevels makes ffmpeg write the level before each message. A decoder that meets
// damaged data repairs the picture and goes on, so an error is only visible there.
const LogLevels = "level+warning"

// ffv1 encodes without any loss, in the pixel format of the source.
func ffv1(s media.Stream, threads int) (encoding, error) {
	if !slices.Contains(FFV1Formats, s.PixelFormat) {
		return encoding{}, fmt.Errorf("%w: ffkube cannot store the pixel format %q in FFV1 without changing it; video.copy keeps the video as it is",
			ErrUnsupported, s.PixelFormat)
	}
	stored := strings.Replace(s.PixelFormat, "yuvj", "yuv", 1)
	args := []string{
		// Version 3 is the newest stable one, and the one that archives ask for.
		"-level:{n}", "3",
		// The default coder makes files of clean videos a fifth larger.
		"-coder:{n}", "range_tab", "-context:{n}", "0",
		// Every picture stands alone and has checksums, so damage stays small and is
		// noticed.
		"-g:{n}", "1", "-slicecrc:{n}", "1",
		"-pix_fmt:{n}", stored,
		// By default, ffmpeg drops or repeats pictures if their times look wrong.
		"-fps_mode:{n}", "passthrough",
		"-threads:{n}", strconv.Itoa(max(threads, 1)),
	}
	if s.Range != "" && s.Range != "unknown" {
		// Without this, ffmpeg changes the pixels of videos with the full range.
		args = append(args, "-color_range:{n}", s.Range)
	}
	return encoding{
		encoder: "ffv1", codec: "ffv1", args: args, reason: "lossless, as " + stored,
		pixelFormat: stored, unchanged: true, lossless: true,
		// If the size or the pixel format changes inside the video, ffmpeg would
		// convert the rest to the first ones. Without the filter it stops.
		inputArgs: []string{"-v", LogLevels, "-noautorotate", "-reinit_filter:v", "0"},
	}, nil
}

// SourceHashArgs come after Args. They make ffmpeg also write a checksum of all decoded
// pixels of the source to file. The source is decoded only once, so what is
// compared later is what the encoder really got.
func (p *Plan) SourceHashArgs(file string) []string {
	return hashArgs(p.Video().Source.Index, file)
}

// ResultHashArgs do the same for the video of the result.
func (p *Plan) ResultHashArgs(encoded, file string) []string {
	return append([]string{"-hide_banner", "-nostdin", "-y", "-v", LogLevels, "-nostats", "-progress", "pipe:1",
		"-protocol_whitelist", "file", "-noautorotate", "-reinit_filter:v", "0", "-i", "file:" + encoded}, hashArgs(0, file)...)
}

func hashArgs(stream int, file string) []string {
	// Without -noautoscale, pictures of another size would be scaled to the first one
	// here too, and the loss would not be found.
	return []string{"-map", "0:" + strconv.Itoa(stream), "-noautoscale", "-c:v", "rawvideo", "-fps_mode", "passthrough",
		"-f", "streamhash", "-hash", "sha256", "file:" + file}
}
