package convert

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/Toastyice/ffkube/internal/media"
	"github.com/Toastyice/ffkube/internal/plan"
)

const (
	maxLoggedMessages = 50
	errorTail         = 8
	// Warnings end up in the status of the Transcode, so they must stay short.
	maxWarnings      = 5
	maxWarningLength = 200
)

var harmless = []string{
	// x265 prints this for every thread in a container. It only means that
	// threads are not pinned to a CPU socket.
	"unable to set thread affinity for NUMA node mask",
	// Old statistics such as DURATION, which would be wrong after encoding.
	"Discarding stream metadata",
	// Recorders write a title or date to MP4 files in an unusual form. It has
	// nothing to do with video or audio.
	"UDTA parsing failed retrying raw",
	// Printed for most audio that is copied into MP4, which plays normally.
	"codec frame size is not set",
	// PCM tracks often do not name their speakers. With one or two channels there
	// is no doubt; with more, the guess can be wrong and stays a warning.
	"Guessed Channel Layout: mono", "Guessed Channel Layout: stereo",
	// FLAC from TrueHD, which ffmpeg decodes to 32 bits although it has at most 24.
	// The plan never gives FLAC a track that really has more.
	"encoding as 24 bits-per-sample, more is considered experimental",
	// Printed for M4A files because of their cover picture. The sound is not affected.
	"stream 0, timescale not set",
	// Printed for videos with the full colour range. ffmpeg reads the range from
	// the file and keeps it.
	"deprecated pixel format used, make sure you did set range correctly",
}

func isHarmless(line string) bool {
	return slices.ContainsFunc(harmless, func(h string) bool { return strings.Contains(line, h) })
}

// ffmpeg prints this instead of the same line again.
var repeated = regexp.MustCompile(`^Last message repeated \d+ times$`)

// unread is what ffmpeg prints if it cannot read the source to the end, for example because
// the NAS restarts. It still ends normally, with a result that is too short.
const unread = "Error during demuxing"

// address is different in every run and says nothing: "[in#0 @ 0x7f3a]".
var address = regexp.MustCompile(` @ 0x[0-9a-f]+`)

// addWarning keeps the first few different messages.
func addWarning(warnings []string, line string) []string {
	line = "ffmpeg: " + address.ReplaceAllString(line, "")
	if len(line) > maxWarningLength {
		line = strings.ToValidUTF8(line[:maxWarningLength], "") + "..."
	}
	const more = "ffmpeg printed more messages, see the log"
	switch {
	case strings.Contains(line, unread) && !slices.Contains(warnings, line):
		return append(warnings, line) // always, because it decides about another try
	case slices.Contains(warnings, line) || len(warnings) > maxWarnings:
		return warnings
	case len(warnings) == maxWarnings:
		return append(warnings, more)
	}
	return append(warnings, line)
}

// errComplaint means that ffmpeg went on after an error and ended normally. It does so
// for most damaged videos, also with -xerror.
var errComplaint = errors.New("ffmpeg reported an error")

// corrupt is only a warning for ffmpeg, but means the same as an error: the decoder has
// repaired this picture. Often no other message says so.
const corrupt = "corrupt decoded frame"

// level is what ffmpeg writes before each message with plan.LogLevels.
var level = regexp.MustCompile(`(^|\] )\[(warning|error|fatal|panic)\] `)

// runFFmpeg returns the messages ffmpeg printed, for the status. It trusts only
// the exit code here; "progress=end" is also printed by failed runs. It stops ffmpeg
// when the result gets larger than room, in bytes. With plan.LogLevels among the
// arguments, a message about an error or a repaired picture becomes errComplaint.
func (c *Converter) runFFmpeg(ctx context.Context, stage string, args []string, video media.Track, room int64) ([]string, error) {
	c.logCommand(stage, args)
	cmd := exec.CommandContext(ctx, c.FFmpeg, args...)
	cmd.Dir = c.dir
	// SVT-AV1 writes its settings to the messages unless told to print only errors.
	cmd.Env = append(os.Environ(), "SVT_LOG=1")
	// Give ffmpeg a chance to stop cleanly, then kill it.
	cmd.Cancel = func() error { return cmd.Process.Signal(stopSignal(ctx)) }
	cmd.WaitDelay = 10 * time.Second
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}

	var tail, warnings []string
	tooLarge, complaint := false, "" // only read after wg.Wait
	levels := slices.Contains(args, plan.LogLevels)
	var wg sync.WaitGroup
	wg.Go(func() {
		c.readProgress(stdout, stage, video, func(written int64) {
			if written > room && !tooLarge {
				tooLarge = true
				// Not a clean stop: finishing the file would write even more.
				_ = cmd.Process.Kill()
			}
		})
	})
	wg.Go(func() {
		sc := bufio.NewScanner(stderr)
		messages, ignored := 0, false
		for sc.Scan() {
			line, serious := strings.TrimSpace(sc.Text()), false
			if levels {
				if m := level.FindStringSubmatch(line); m != nil {
					line, serious = level.ReplaceAllString(line, "$1"), m[2] != "warning" || strings.HasSuffix(line, corrupt)
				}
			}
			repeat := repeated.MatchString(line)
			if !repeat { // a repetition is as harmless as the line before it
				ignored = isHarmless(line)
			}
			if line == "" || ignored {
				continue
			}
			if serious && (complaint == "" || strings.Contains(line, unread)) {
				complaint = address.ReplaceAllString(line, "")
			}
			if messages++; messages <= maxLoggedMessages {
				c.Log.Warn("ffmpeg", "message", line)
			}
			if !repeat {
				warnings = addWarning(warnings, line)
			}
			if tail = append(tail, line); len(tail) > errorTail {
				tail = tail[1:]
			}
		}
		_, _ = io.Copy(io.Discard, stderr) // never block ffmpeg on an over-long line
	})
	wg.Wait()
	err = cmd.Wait()
	switch {
	case err != nil && ctx.Err() != nil:
		return nil, ctx.Err()
	case tooLarge: // also if ffmpeg was faster than the signal
		return nil, c.tooLarge()
	case err != nil:
		return nil, fmt.Errorf("ffmpeg failed: %w: %s", err, strings.Join(tail, " | "))
	case complaint != "":
		return nil, fmt.Errorf("%w: %s", errComplaint, complaint)
	}
	return warnings, nil
}

func stopSignal(ctx context.Context) os.Signal {
	if errors.Is(context.Cause(ctx), ErrTooLarge) {
		return os.Kill // finishing the file would write even more
	}
	return syscall.SIGTERM
}

func (c *Converter) logCommand(stage string, args []string) {
	if stage != StageSampling { // there can be 200 of them for one file
		c.Log.Info("running ffmpeg", "command", ShellQuote(append([]string{c.FFmpeg}, args...)))
	}
}

// readProgress counts video frames. The time and speed that ffmpeg reports are
// no use: they follow the track that is furthest behind, and so stop at the
// last subtitle. Only without a video, when there is one track, they are right. The size of the result so far goes to written.
func (c *Converter) readProgress(r io.Reader, stage string, video media.Track, written func(int64)) {
	var done int64
	var fps, speed float64
	var position time.Duration
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		key, value, _ := strings.Cut(sc.Text(), "=")
		value = strings.TrimSpace(value)
		switch key {
		case "frame":
			done, _ = strconv.ParseInt(value, 10, 64)
		case "fps":
			fps, _ = strconv.ParseFloat(value, 64)
		case "out_time_us":
			n, _ := strconv.ParseInt(value, 10, 64)
			position = time.Duration(n) * time.Microsecond
		case "speed":
			speed, _ = strconv.ParseFloat(strings.TrimSuffix(value, "x"), 64)
		case "total_size": // N/A if ffmpeg writes no file
			if size, err := strconv.ParseInt(value, 10, 64); err == nil {
				written(size)
			}
		case "progress": // the last line of each report
			p := encodingProgress(done, fps, video)
			if video.Packets == 0 {
				p = audioProgress(position, speed, video.Span())
			}
			p.Stage = stage
			if stage == StageSampling { // nobody knows yet how many samples it takes
				p = Progress{Stage: stage}
			} else if stage != StageEncoding && stage != StageCopying {
				// The encoding is over, so its percentage stays at 100.
				p = Progress{Stage: stage, Percent: 100, RemainingSeconds: p.RemainingSeconds}
			}
			c.show(p)
		}
	}
	_, _ = io.Copy(io.Discard, r)
}

func encodingProgress(done int64, fps float64, video media.Track) Progress {
	p := Progress{Stage: StageEncoding, FPS: fps}
	total := video.Packets
	if total <= 0 {
		return p
	}
	done = min(max(done, 0), total)
	p.Percent = int32(100 * done / total)
	if fps > 0 {
		p.Speed = fps * video.Span().Seconds() / float64(total)
		p.RemainingSeconds = int64(float64(total-done) / fps)
	}
	return p
}

func audioProgress(position time.Duration, speed float64, length time.Duration) Progress {
	p := Progress{Stage: StageEncoding, Speed: speed}
	if length <= 0 {
		return p
	}
	position = min(max(position, 0), length)
	p.Percent = int32(100 * position / length)
	if speed > 0 {
		p.RemainingSeconds = int64((length - position).Seconds() / speed)
	}
	return p
}

func (c *Converter) show(p Progress) {
	if c.Progress != nil {
		c.Progress(p)
	}
}

// ShellQuote formats a command so that it can be pasted into a shell.
func ShellQuote(args []string) string {
	quoted := make([]string, len(args))
	for i, a := range args {
		if a != "" && strings.Trim(a, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-_=+:,./@%") == "" {
			quoted[i] = a
			continue
		}
		quoted[i] = "'" + strings.ReplaceAll(a, "'", `'\''`) + "'"
	}
	return strings.Join(quoted, " ")
}
