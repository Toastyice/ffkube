package convert

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/Toastyice/ffkube/internal/media"
	"github.com/Toastyice/ffkube/internal/plan"
)

const (
	// timeTolerance is for MKV, which rounds every time to a millisecond.
	timeTolerance = 2 * time.Millisecond
	// syncTolerance is how far sound may move against the picture. Audio encoders
	// begin with a short silence. Below this, nobody notices a difference.
	syncTolerance = 50 * time.Millisecond
)

// checkCopyable finds what only the packets of the source show. ffmpeg copies such
// files without an error, but not correctly.
func checkCopyable(pl *plan.Plan, src media.Tracks) error {
	switch video := src[pl.Video().Source.Index]; {
	case video.NoTime > 0:
		// Typical for AVI. Guessed times would show the frames in a wrong order.
		return fmt.Errorf("%w: %d of %d video frames do not say when they are shown, so the video cannot be copied; it needs a new encoding",
			plan.ErrUnsupported, video.NoTime, video.Packets)
	case video.Hidden > 0 && pl.Extension() == ".mkv":
		return fmt.Errorf("%w: the file has %d video frames that players must not show, which MKV cannot store; use container: mp4 or mov, or a new encoding",
			plan.ErrUnsupported, video.Hidden)
	}
	return nil
}

// checkCopy compares a copied video with its source. Nothing may be different, so
// this is stricter than checkOutput, which must run before.
func checkCopy(pl *plan.Plan, src media.Tracks, out *media.Info, got media.Tracks) error {
	fail := func(format string, args ...any) error {
		return fmt.Errorf("%w: %s", ErrVerify, fmt.Sprintf(format, args...))
	}
	source, have := pl.Video().Source, out.Streams[0]
	before, after := src[source.Index], got[have.Index]
	if before.Packets != after.Packets {
		return fail("the copied video has %d frames, expected %d", after.Packets, before.Packets)
	}
	if after.Hidden != before.Hidden && after.Hidden != before.Hidden+before.BeforeFirst() { // for the second, see hiddenStart
		return fail("players would skip %d frames of the copied video, expected %d", after.Hidden, before.Hidden)
	}
	if n, same := before.SameTimes(after, timeTolerance); !same {
		return fail("frame %d of the copied video is shown at a different time", n+1)
	}
	for i, o := range pl.Outputs {
		if o.Source.Type != "audio" {
			continue
		}
		a, b := src[o.Source.Index], got[out.Streams[i].Index]
		moved := (b.Start - after.Start) - (a.Start - before.Start)
		if !o.Copied() { // an encoder gets only what is heard
			moved = (b.Shown - after.Start) - (a.Shown - before.Start)
		}
		if moved > syncTolerance || moved < -syncTolerance {
			return fail("%s moved by %s against the video", plan.Describe(o.Source), moved.Round(time.Millisecond))
		}
	}
	if err := sameVideo(source, have); err != nil {
		return fail("%s", err)
	}
	return nil
}

// hiddenStart returns a warning if players skip frames at the start that the source has.
// In a recording that starts in the middle of a scene, some frames are stored after the
// first one, but shown before it. MP4 and MOV keep them, but begin with the first one.
// They usually need earlier frames that the recording does not have.
func hiddenStart(before, after media.Track) string {
	if after.Hidden <= before.Hidden {
		return ""
	}
	return fmt.Sprintf("the video starts in the middle of a scene; its first %d frames are still in the file, but players skip them", after.Hidden-before.Hidden)
}

// sameVideo compares what the header says about a video.
func sameVideo(source, have media.Stream) error {
	for _, c := range []struct{ name, before, after string }{
		// yuvj420p is yuv420p with the full colour range, which is compared below.
		{"pixel format", strings.Replace(source.PixelFormat, "yuvj", "yuv", 1), strings.Replace(have.PixelFormat, "yuvj", "yuv", 1)},
		{"colour primaries", source.Primaries, have.Primaries},
		{"colour transfer", source.Transfer, have.Transfer},
		{"colour matrix", source.Matrix, have.Matrix},
		{"colour range", source.Range, have.Range},
	} {
		if c.name == "colour range" && c.after == "" {
			c.after = "tv" // what players assume, and MP4 does not always say it
		}
		if known := c.before != "" && c.before != "unknown"; known && c.before != c.after {
			return fmt.Errorf("the %s changed from %q to %q", c.name, c.before, c.after)
		}
	}
	if a, b := pixelShape(source), pixelShape(have); math.Abs(a-b) > 0.002*a {
		return fmt.Errorf("the shape of the pixels changed from %q to %q", source.PixelShape, have.PixelShape)
	}
	if source.LabelledInterlaced() && !have.LabelledInterlaced() {
		return errors.New("the video is no longer marked as interlaced")
	}
	if a, b := turned(source), turned(have); a != b {
		return fmt.Errorf("the note to turn the picture changed from %v to %v", a, b)
	}
	if source.Transparent() != have.Transparent() {
		return errors.New("the video is no longer marked as transparent")
	}
	if a, b := source.DolbyVision(), have.DolbyVision(); (a == nil) != (b == nil) || a != nil && *a != *b {
		return fmt.Errorf("the description of Dolby Vision changed from %+v to %+v", a, b)
	}
	for _, d := range source.SideData {
		// Hints about the bitrate, and a note that turns the picture by nothing.
		if d.Type != "CPB properties" && d.Type != "Display Matrix" && !have.Has(d.Type) {
			return fmt.Errorf("the video lost its %q", d.Type)
		}
	}
	return nil
}

// turned returns the four numbers that turn and mirror a picture, in hundredths. The
// others move it, which has no meaning for a single video.
func turned(s media.Stream) [4]int {
	for _, d := range s.SideData {
		if d.Type != "Display Matrix" {
			continue
		}
		// Three lines, each with a number, a colon and three values.
		var values []float64
		for line := range strings.Lines(d.Matrix) {
			_, row, _ := strings.Cut(line, ":")
			for _, field := range strings.Fields(row) {
				v, _ := strconv.ParseFloat(field, 64)
				values = append(values, v)
			}
		}
		if len(values) != 9 {
			break
		}
		var out [4]int
		for i, at := range []int{0, 1, 3, 4} {
			out[i] = int(math.Round(100 * values[at] / 65536))
		}
		return out
	}
	return [4]int{100, 0, 0, 100}
}

// checkHash compares the checksum that ffmpeg made of the source while it copied it
// with one of the finished file.
func (c *Converter) checkHash(ctx context.Context, sourceHash, out string, video media.Stream) error {
	hashFile := out + ".hash"
	args := append([]string{"-v", "error", "-nostdin", "-nostats", "-progress", "pipe:1", "-protocol_whitelist", "file", "-i", "file:" + out},
		plan.HashArgs(video, hashFile)...)
	if _, err := c.runFFmpeg(ctx, StageVerifying, args, media.Track{}, math.MaxInt64); err != nil {
		if ctx.Err() != nil {
			return err
		}
		return fmt.Errorf("%w: %w", ErrVerify, err)
	}
	before, err := readPacketHash(sourceHash)
	if err != nil {
		return err
	}
	after, err := readPacketHash(hashFile)
	if err != nil {
		return err
	}
	if before != after {
		return fmt.Errorf("%w: the copied video is not the same as the original", ErrVerify)
	}
	return nil
}

// readPacketHash returns the size and checksum of the only stream in a file from HashArgs,
// and removes the file.
func readPacketHash(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	_ = os.Remove(path) // the folder is removed later anyway
	hash := ""
	for line := range strings.Lines(string(data)) {
		// After the checksum come those of extra data, such as for Dolby Vision. That is
		// compared by sameVideo, because formats store it differently.
		if fields := strings.Split(line, ","); !strings.HasPrefix(line, "#") && len(fields) >= 3 && hash == "" {
			hash = strings.TrimSpace(fields[1]) + " " + strings.TrimSpace(fields[2])
		} else if !strings.HasPrefix(line, "#") {
			return "", fmt.Errorf("%w: ffmpeg wrote an unexpected checksum %.100q", ErrVerify, line)
		}
	}
	if hash == "" {
		return "", fmt.Errorf("%w: ffmpeg wrote no checksum to %s", ErrVerify, filepath.Base(path))
	}
	return hash, nil
}
