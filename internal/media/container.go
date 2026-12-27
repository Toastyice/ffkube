package media

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// containerOf tells apart formats that ffprobe gives one name: MKV and WebM, and MP4
// and MOV. It returns the name that a profile uses, or nothing if that is not certain.
func containerOf(path, format, brand string, audio []Stream) (string, error) {
	switch format {
	case "mp3", "flac":
		return format, nil
	case "ogg":
		if len(audio) == 1 && audio[0].Codec == "opus" {
			return "opus", nil
		}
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
		// Not every program writes the brand of Apple.
		ext := strings.ToLower(filepath.Ext(path))
		if brand == "M4A " || brand == "M4B " || ext == ".m4a" || ext == ".m4b" {
			return "m4a", nil
		}
		if slices.Contains([]string{"isom", "iso2", "iso4", "iso5", "iso6", "mp41", "mp42", "avc1"}, brand) {
			return "mp4", nil
		}
	}
	return "", nil
}
