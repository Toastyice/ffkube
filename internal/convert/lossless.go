package convert

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/Toastyice/ffkube/internal/media"
	"github.com/Toastyice/ffkube/internal/plan"
)

// sourceHash is where the checksum of the source is, for a result in the same folder.
// It stays there for a second result, if the original video is kept.
func sourceHash(out string) string { return filepath.Join(filepath.Dir(out), "source.hash") }

// sourceError recognises the failures of a lossless encoding that say something about
// the source. Another try would end in the same way.
func sourceError(err error) error {
	const advice = "video.copy keeps such a video as it is"
	switch {
	case strings.Contains(err.Error(), unread): // perhaps only the share had a problem
	case errors.Is(err, errComplaint):
		// ffmpeg has repaired the pictures. The result would have the repairs instead of
		// the original data, and nothing would show where.
		return fmt.Errorf("%w: a lossless copy would hide the damage; %s: %w", ErrBadInput, advice, err)
	case strings.Contains(err.Error(), "Frame size or pixel format does not match the encoder"):
		return fmt.Errorf("%w: the size or the pixel format changes inside the video; %s", plan.ErrUnsupported, advice)
	}
	return err
}

// checkLossless decodes the result and compares every pixel with what the encoder got.
func (c *Converter) checkLossless(ctx context.Context, pl *plan.Plan, encoded string, have media.Stream, before, after media.Track) error {
	source := pl.Video().Source
	if !pl.Video().Copied() && after.Packets < before.Packets {
		// The rest was never decoded, so it is also missing in the checksum.
		return fmt.Errorf("%w: the video has %d frames, but only %d can be shown, for example because it was trimmed; "+
			"a lossless copy would lose the others; video.copy keeps them", plan.ErrUnsupported, before.Packets, after.Packets)
	}
	if err := checkLabels(source, have); err != nil {
		return fmt.Errorf("%w: %w", ErrVerify, err)
	}
	c.Log.Info("comparing every pixel with the source")
	c.show(Progress{Stage: StageComparing, Percent: 100})
	result := filepath.Join(filepath.Dir(encoded), "result.hash")
	if _, err := c.runFFmpeg(ctx, StageComparing, pl.ResultHashArgs(encoded, result), after, math.MaxInt64); err != nil {
		// A killed ffmpeg says nothing about the result.
		if exit := new(exec.ExitError); errors.Is(err, errComplaint) || errors.As(err, &exit) && exit.Exited() {
			return fmt.Errorf("%w: the result cannot be decoded: %w", ErrVerify, err)
		}
		return err
	}
	want, err := readHash(sourceHash(encoded))
	if err != nil {
		return err
	}
	got, err := readHash(result)
	if err != nil {
		return err
	}
	if got != want {
		return fmt.Errorf("%w: the pixels are not those of the source: %s, expected %s", ErrVerify, got, want)
	}
	c.Log.Info("every pixel is the same", "checksum", got.sum)
	return nil
}

// pixels stands for all decoded frames of a video. All frames have the same size, so
// the same number of bytes also means the same number of frames.
type pixels struct {
	bytes int64
	sum   string
}

func (p pixels) String() string {
	return fmt.Sprintf("%d bytes with the checksum %.16s", p.bytes, p.sum)
}

// readHash reads the one line that ffmpeg writes: stream, size, hash. HDR data may
// follow, but codecs store it with different rounding; checkHDR compares it.
func readHash(file string) (pixels, error) {
	data, err := os.ReadFile(file)
	if err != nil {
		return pixels{}, err
	}
	var found []pixels
	for line := range strings.Lines(string(data)) {
		if strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Split(line, ",")
		if len(fields) < 3 {
			return pixels{}, fmt.Errorf("read checksum: unexpected line %q", line)
		}
		size, err := strconv.ParseInt(strings.TrimSpace(fields[1]), 10, 64)
		sum := strings.TrimSpace(fields[2])
		if err != nil || size <= 0 || len(sum) != 64 {
			return pixels{}, fmt.Errorf("read checksum: unexpected line %q", line)
		}
		found = append(found, pixels{size, sum})
	}
	if len(found) != 1 {
		return pixels{}, fmt.Errorf("read checksum: found %d, expected 1", len(found))
	}
	return found[0], nil
}

// checkLabels compares what a player needs to show the pixels in the right way.
func checkLabels(source, have media.Stream) error {
	for _, l := range []struct{ name, before, after string }{
		{"colour range", source.Range, have.Range},
		{"colour primaries", source.Primaries, have.Primaries},
		{"colour transfer", source.Transfer, have.Transfer},
		{"colour matrix", source.Matrix, have.Matrix},
	} {
		// What the source does not say, ffmpeg may fill in.
		if l.before != "" && l.before != "unknown" && l.before != l.after {
			return fmt.Errorf("the %s changed from %q to %q", l.name, l.before, l.after)
		}
	}
	// The label of a frame can say interlaced where the file says nothing, as in DV.
	if source.LabelledInterlaced() && !have.LabelledInterlaced() {
		return fmt.Errorf("the field order changed from %q to %q", source.FieldOrder, have.FieldOrder)
	}
	if a, b := rotation(source), rotation(have); math.Abs(math.Remainder(a-b, 360)) > 0.5 {
		return fmt.Errorf("the rotation changed from %v to %v degrees", a, b)
	}
	// MKV stores the size on the screen in whole pixels.
	if a, b := pixelShape(source), pixelShape(have); math.Abs(a-b) > 0.01*a {
		return fmt.Errorf("the shape of the pixels changed from %q to %q", source.PixelShape, have.PixelShape)
	}
	return nil
}

func rotation(s media.Stream) float64 {
	for _, d := range s.SideData {
		if d.Rotation != 0 {
			return d.Rotation
		}
	}
	return 0
}

// pixelShape is 1 for square pixels, which is also what players assume.
func pixelShape(s media.Stream) float64 {
	a, b, _ := strings.Cut(s.PixelShape, ":")
	x, err1 := strconv.ParseFloat(a, 64)
	y, err2 := strconv.ParseFloat(b, 64)
	if err1 != nil || err2 != nil || x <= 0 || y <= 0 {
		return 1
	}
	return x / y
}
