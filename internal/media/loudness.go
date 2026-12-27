package media

import (
	"bufio"
	"context"
	"io"
	"math"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
)

// Loudness is how loud a whole track sounds on average, in LUFS, and its highest peak, in
// dB below the point where it is distorted (EBU R 128).
type Loudness struct{ Average, Peak float64 }

// Silent reports whether there is nothing that could be louder.
func (l Loudness) Silent() bool { return l.Average <= -70 || math.IsInf(l.Peak, -1) }

// Loudness runs ffmpeg with plan.LoudnessArgs, and returns the results by the numbers that
// the meters have there.
func (p Prober) Loudness(ctx context.Context, args []string) (map[int]Loudness, error) {
	cmd := exec.CommandContext(ctx, p.FFmpeg, args...)
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	found, last := readLoudness(stderr)
	if err := cmd.Wait(); err != nil {
		return nil, probeError(ctx, err, last)
	}
	return found, nil
}

var (
	meter      = regexp.MustCompile(`^\[ebur128@t(\d+) @ [^]]*\] Summary:`)
	meterValue = regexp.MustCompile(`^\s+(I|Peak):\s+(\S+) (LUFS|dBFS)$`)
)

// readLoudness reads the messages of ffmpeg. The last one says why it failed, if it did. It
// keeps no others: a damaged file can have millions.
func readLoudness(r io.Reader) (found map[int]Loudness, last string) {
	found = map[int]Loudness{}
	current := -1
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		line := sc.Text()
		if strings.TrimSpace(line) != "" {
			last = line
		}
		if m := meter.FindStringSubmatch(line); m != nil {
			current, _ = strconv.Atoi(m[1])
			continue
		}
		m := meterValue.FindStringSubmatch(line)
		if m == nil || current < 0 {
			continue
		}
		value, err := strconv.ParseFloat(m[2], 64) // also -inf
		if err != nil {
			continue
		}
		l := found[current]
		if m[1] == "I" {
			l.Average = value
		} else {
			l.Peak = value
		}
		found[current] = l
	}
	_, _ = io.Copy(io.Discard, r)
	return found, last
}
