package media

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"os/exec"
	"strconv"
)

// parameterSets lets ffmpeg remove everything but the parameter sets from a video.
// The first filter brings those from the header of the file into the stream.
var parameterSets = map[string]struct{ filters, format string }{
	"hevc": {"hevc_mp4toannexb,filter_units=pass_types=32-34", "hevc"},
	"h264": {"h264_mp4toannexb,filter_units=pass_types=7|8", "h264"},
}

// ParameterSetsChange reports whether an H.264 or H.265 video has other parameter
// sets later on than at its start. A player needs these settings for decoding. TV
// recordings and joined files can change them; files that keep them only in the
// header then become unreadable from there on, while ffmpeg reports no problem.
// For other codecs the answer is always false. It reads the file up to the first
// change, but does not decode it.
func (p Prober) ParameterSetsChange(ctx context.Context, path string, s Stream) (bool, error) {
	kind, ok := parameterSets[s.Codec]
	if !ok {
		return false, nil
	}
	args := func(limit ...string) []string {
		a := []string{"-v", "error", "-nostdin", "-protocol_whitelist", "file", "-i", "file:" + path,
			"-map", "0:" + strconv.Itoa(s.Index), "-c", "copy", "-bsf", kind.filters}
		return append(append(a, limit...), "-f", kind.format, "-")
	}
	first, _, err := output(ctx, p.FFmpeg, args("-frames:v", "1")...)
	if err != nil {
		return false, err
	}
	known := map[string]bool{}
	units := unitScanner(bytes.NewReader(first))
	for units.Scan() {
		known[units.Text()] = true
	}

	var stderr bytes.Buffer
	cmd := exec.CommandContext(ctx, p.FFmpeg, args()...)
	cmd.Stderr = &stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return false, err
	}
	if err := cmd.Start(); err != nil {
		return false, fmt.Errorf("run ffmpeg: %w", err)
	}
	changed := false
	units = unitScanner(stdout)
	for !changed && units.Scan() {
		changed = !known[units.Text()]
	}
	scanErr := units.Err()
	if changed || scanErr != nil {
		_ = cmd.Process.Kill() // the rest does not matter
	}
	err = cmd.Wait()
	switch {
	case ctx.Err() != nil:
		return false, ctx.Err()
	case changed:
		return true, nil
	case scanErr != nil:
		return false, fmt.Errorf("read parameter sets: %w", scanErr)
	case err != nil:
		return false, probeError(ctx, err, stderr.String())
	}
	return false, nil
}

// unitScanner splits a raw video at its start codes, the bytes 0 0 1. Units never
// contain these and never end with a 0, so zeros at the end belong to the next one.
func unitScanner(r io.Reader) *bufio.Scanner {
	sc := bufio.NewScanner(r)
	sc.Buffer(nil, 1<<20)
	sc.Split(func(data []byte, atEOF bool) (int, []byte, error) {
		if i := bytes.Index(data, []byte{0, 0, 1}); i >= 0 {
			return i + 3, bytes.TrimRight(data[:i], "\x00"), nil
		}
		if atEOF && len(data) > 0 {
			return len(data), bytes.TrimRight(data, "\x00"), nil
		}
		return 0, nil, nil
	})
	return sc
}
