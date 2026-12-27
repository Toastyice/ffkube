package media

import (
	"bytes"
	"encoding/binary"
	"testing"
	"time"
)

func TestPromisedWAV(t *testing.T) {
	t.Parallel()
	chunk := func(id string, size uint32, content ...byte) []byte {
		return append(binary.LittleEndian.AppendUint32([]byte(id), size), content...)
	}
	// 2 channels, 48000 Hz, 16 bits: 192000 bytes per second
	format := chunk("fmt ", 16, 1, 0, 2, 0, 0x80, 0xbb, 0, 0, 0, 0xee, 2, 0, 4, 0, 16, 0)
	for name, tc := range map[string]struct {
		chunks [][]byte
		want   time.Duration
	}{
		"plain":                   {[][]byte{format, chunk("data", 1920000)}, 10 * time.Second},
		"after a chunk, odd size": {[][]byte{chunk("LIST", 3, 'a', 'b', 'c', 0), format, chunk("data", 96000)}, time.Second / 2},
		"size of a pipe":          {[][]byte{format, chunk("data", 0xffffffff)}, 0},
		"size of a pipe from sox": {[][]byte{format, chunk("data", 0x7ffff000)}, 0},
		"no size":                 {[][]byte{format, chunk("data", 0)}, 0},
		"no format":               {[][]byte{chunk("data", 1920000)}, 0},
		"no sound":                {[][]byte{format}, 0},
		"cut off in the format":   {[][]byte{format[:14]}, 0},
	} {
		got, err := promisedWAV(bytes.NewReader(append([]byte("RIFF\x00\x00\x00\x00WAVE"), bytes.Join(tc.chunks, nil)...)))
		if err != nil || got != tc.want {
			t.Errorf("%s: got %s, %v, want %s", name, got, err, tc.want)
		}
	}
}
