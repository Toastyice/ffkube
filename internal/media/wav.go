package media

import (
	"encoding/binary"
	"errors"
	"io"
	"os"
	"time"
)

// Programs that write to a pipe do not know the length yet, and put a very large number there.
const wavPlaceholder = 0x7fff0000

// promisedWAV returns how long a WAV file should be, by the size of the sound in its
// header. ffprobe ignores that size if the file is shorter, so a file that was cut off
// would look complete. It is 0 if the header does not say.
func promisedWAV(r io.ReadSeeker) (time.Duration, error) {
	if _, err := r.Seek(12, io.SeekStart); err != nil { // "RIFF", a size, "WAVE"
		return 0, err
	}
	var bytesPerSecond uint32
	for {
		var chunk struct {
			ID   [4]byte
			Size uint32
		}
		if err := binary.Read(r, binary.LittleEndian, &chunk); err != nil {
			return 0, ignoreEnd(err)
		}
		next := int64(chunk.Size) + int64(chunk.Size%2) // chunks start at even places
		switch string(chunk.ID[:]) {
		case "data":
			if bytesPerSecond == 0 || chunk.Size >= wavPlaceholder {
				return 0, nil
			}
			return time.Duration(float64(chunk.Size) / float64(bytesPerSecond) * float64(time.Second)), nil
		case "fmt ":
			var format struct {
				Codec, Channels            uint16
				SampleRate, BytesPerSecond uint32
			}
			if err := binary.Read(r, binary.LittleEndian, &format); err != nil {
				return 0, ignoreEnd(err)
			}
			bytesPerSecond = format.BytesPerSecond
			next -= int64(binary.Size(format))
		}
		if _, err := r.Seek(next, io.SeekCurrent); err != nil {
			return 0, err
		}
	}
}

func promisedByFile(path string) (time.Duration, error) {
	f, err := os.Open(path)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	return promisedWAV(f)
}

// ignoreEnd is for a header that is cut off itself. ffprobe has already judged that.
func ignoreEnd(err error) error {
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return nil
	}
	return err
}
