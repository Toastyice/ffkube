package media

import (
	"math"
	"strings"
	"testing"
)

func TestReadLoudness(t *testing.T) {
	const text = `Input #0, matroska,webm, from 'file:a.mkv':
    I:         -1.0 LUFS
[ebur128@t0 @ 0x7f383bd5ca00] Summary:

  Integrated loudness:
    I:         -27.4 LUFS
    Threshold: -37.4 LUFS

  Loudness range:
    LRA:        14.4 LU
    LRA low:   -33.0 LUFS

  True peak:
    Peak:       -5.1 dBFS
[ebur128@t12 @ 0x7f383bd5cc00] Summary:
    I:         -70.0 LUFS
    Peak:       -inf dBFS

the last words
`
	got, last := readLoudness(strings.NewReader(text))
	if len(got) != 2 || got[0] != (Loudness{-27.4, -5.1}) || got[12] != (Loudness{-70, math.Inf(-1)}) || last != "the last words" {
		t.Errorf("got %v, %q", got, last)
	}
	if got[0].Silent() || !got[12].Silent() {
		t.Error("only the second one is silent")
	}
}
