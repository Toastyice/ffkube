package media

import (
	"bytes"
	"io"
	"os"
	"slices"
)

// containerOf tells apart formats that ffprobe gives one name: MKV and WebM, and MP4
// and MOV. It returns "mkv", "mp4", "mov", or nothing if that is not certain.
func containerOf(path, format, brand string) (string, error) {
	switch format {
	case "matroska,webm":
		f, err := os.Open(path)
		if err != nil {
			return "", err
		}
		defer f.Close()
		start, err := io.ReadAll(io.LimitReader(f, 1024))
		if err != nil {
			return "", err
		}
		// The field DocType, its length 8, and its value.
		if bytes.Contains(start, []byte("\x42\x82\x88matroska")) {
			return "mkv", nil
		}
	case "mov,mp4,m4a,3gp,3g2,mj2":
		if brand == "qt  " {
			return "mov", nil
		}
		if slices.Contains([]string{"isom", "iso2", "iso4", "iso5", "iso6", "mp41", "mp42", "avc1"}, brand) {
			return "mp4", nil
		}
	}
	return "", nil
}
