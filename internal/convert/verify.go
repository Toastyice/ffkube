package convert

import (
	"cmp"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/Toastyice/ffkube/internal/media"
	"github.com/Toastyice/ffkube/internal/plan"
)

// checkComplete compares what the header promises with what is in the file.
func checkComplete(info *media.Info, audioOnly bool, tracks media.Tracks, drift time.Duration) error {
	if audioOnly {
		if tracks[info.OfType("audio")[0].Index].Packets == 0 {
			return fmt.Errorf("%w: the audio is empty", ErrBadInput)
		}
	} else if video, err := plan.MainVideo(info); err != nil {
		return err
	} else if tracks[video.Index].Packets == 0 {
		return fmt.Errorf("%w: the video stream is empty", ErrBadInput)
	}
	if end := tracks.End(); info.Duration > 0 && end < info.Duration-drift {
		return fmt.Errorf("%w: the header says %s, but the content ends at %s",
			ErrBadInput, round(info.Duration), round(end))
	}
	return nil
}

// checkOutput compares every output stream with its source stream.
func checkOutput(pl *plan.Plan, src media.Tracks, out *media.Info, got media.Tracks, drift time.Duration) error {
	fail := func(format string, args ...any) error {
		return fmt.Errorf("%w: %s", ErrVerify, fmt.Sprintf(format, args...))
	}
	// MP4 stores chapter names and the time code as tracks of their own. The covers of
	// music come after them.
	streams := slices.DeleteFunc(slices.Clone(out.Streams), func(s media.Stream) bool { return s.Type == "data" })
	if len(streams) != len(pl.Outputs) {
		return fail("expected %d streams, found %d", len(pl.Outputs), len(streams))
	}
	for i, want := range pl.Outputs {
		have := streams[i]
		name := plan.Describe(want.Source)
		if have.Type != want.Source.Type || have.Codec != want.Codec {
			return fail("%s became %s %s, expected %s", name, have.Type, have.Codec, want.Codec)
		}
		if have.Type == "attachment" {
			continue
		}
		if want.Cover() {
			if before, after := src[want.Source.Index].Bytes, got[have.Index].Bytes; before != after {
				return fail("the picture %s has %d bytes, expected %d", name, after, before)
			}
			continue
		}
		if want.Channels > 0 && have.Channels != want.Channels {
			return fail("%s has %d channels, expected %d", name, have.Channels, want.Channels)
		}
		if err := checkTrackLabels(want, have); err != nil {
			return fail("%s %s", name, err)
		}
		before, after := src[want.Source.Index], got[have.Index]
		if have.Type == "subtitle" {
			if want.Copied() && after.Packets != before.Packets {
				return fail("%s has %d entries, expected %d", name, after.Packets, before.Packets)
			}
			continue
		}
		if d := after.Span() - before.Span(); d > drift || d < -drift {
			return fail("%s lasts %s, expected %s", name, round(after.Span()), round(before.Span()))
		}
		if before.Packets > 0 && after.Packets == 0 {
			return fail("%s is empty", name)
		}
		if have.Type != "video" {
			continue
		}
		if err := checkVideo(pl, have); err != nil {
			return fail("%s", err)
		}
		if err := checkColours(pl, want, have); err != nil {
			return fail("%s", err)
		}
		if err := checkFrames(pl.Frames(before.Packets), after.Packets, before.Span(), drift); err != nil {
			return fail("%s", err)
		}
	}
	return nil
}

// checkFrames finds frames that are missing in the middle, which do not change the duration.
func checkFrames(expected, have int64, length, drift time.Duration) error {
	missing := expected - have
	if missing > 0 && time.Duration(float64(length)*float64(missing)/float64(expected)) > drift {
		return fmt.Errorf("%d of %d video frames are missing", missing, expected)
	}
	return nil
}

func checkTrackLabels(want plan.Output, have media.Stream) error {
	if have.Language() != want.Language {
		return fmt.Errorf("lost its language, now %s", have.Language())
	}
	if isDefault := have.Disposition["default"] == 1; want.Default != nil && *want.Default != isDefault {
		return fmt.Errorf("is the default track: %v, expected %v", isDefault, *want.Default)
	}
	return nil
}

func checkVideo(pl *plan.Plan, have media.Stream) error {
	if have.Width != pl.Width {
		return fmt.Errorf("video is %d wide, expected %d", have.Width, pl.Width)
	}
	if (pl.Unchanged || pl.Cropped) && have.Height != pl.Height {
		return fmt.Errorf("video is %d high, expected %d", have.Height, pl.Height)
	}
	if pl.Progressive && have.LabelledInterlaced() {
		return fmt.Errorf("video is marked as interlaced (%s)", have.FieldOrder)
	}
	// yuvj420p is yuv420p with the full colour range of the source.
	if pl.PixelFormat != "" && strings.Replace(have.PixelFormat, "yuvj", "yuv", 1) != pl.PixelFormat {
		return fmt.Errorf("pixel format is %s, expected %s", have.PixelFormat, pl.PixelFormat)
	}
	return nil
}

func checkColours(pl *plan.Plan, want plan.Output, have media.Stream) error {
	if pl.ToneMapped {
		return checkToneMapped(have)
	}
	return cmp.Or(checkHDR(want.Source, have), checkProResColours(want, have))
}

// checkHDR compares what a screen needs to show an HDR video correctly. Only a copied
// video can have another kind than HDR10.
func checkHDR(source, have media.Stream) error {
	kind := source.HDR()
	if kind == "" {
		return nil
	}
	if hdr := have.HDR(); hdr != kind {
		return fmt.Errorf("the video is no longer %s, but %q", kind, hdr)
	}
	for _, c := range []struct{ name, before, after string }{
		{"primaries", source.Primaries, have.Primaries},
		{"matrix", source.Matrix, have.Matrix},
		{"range", statedRange(source), statedRange(have)},
	} {
		if c.before != c.after {
			return fmt.Errorf("colour %s changed from %q to %q", c.name, c.before, c.after)
		}
	}
	// Codecs store these numbers in different steps, so they are only nearly equal.
	near := func(a, b float64) bool { return math.Abs(a-b) <= 0.0001+0.001*math.Abs(a) }
	if a, b := source.MasteringDisplay(), have.MasteringDisplay(); a != nil && !slices.EqualFunc(a, b, near) {
		return fmt.Errorf("the mastering display changed from %v to %v", a, b)
	}
	content, average := source.LightLevel()
	if c, a := have.LightLevel(); c != content || a != average {
		return fmt.Errorf("the light level changed from %d/%d to %d/%d", content, average, c, a)
	}
	return nil
}

// checkToneMapped makes sure that a player takes the result for a normal video.
func checkToneMapped(have media.Stream) error {
	if hdr := have.HDR(); hdr != "" {
		return fmt.Errorf("the video is still %s", hdr)
	}
	for _, c := range []struct{ name, value, want string }{
		{"primaries", have.Primaries, "bt709"},
		{"transfer", have.Transfer, "bt709"},
		{"matrix", have.Matrix, "bt709"},
		{"range", statedRange(have), "tv"},
	} {
		if c.value != c.want {
			return fmt.Errorf("colour %s is %q, expected %q", c.name, c.value, c.want)
		}
	}
	if content, _ := have.LightLevel(); content != 0 || have.MasteringDisplay() != nil {
		return errors.New("the video still has the brightness data of HDR")
	}
	return nil
}

// statedRange returns the limited range, tv, for a video that does not name one:
// that is what players assume, and what encoders then write down.
func statedRange(s media.Stream) string {
	if s.Range == "" || s.Range == "unknown" {
		return "tv"
	}
	return s.Range
}

func round(d time.Duration) time.Duration { return d.Round(10 * time.Millisecond) }
