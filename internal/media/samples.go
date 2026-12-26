package media

import (
	"strconv"
	"strings"
)

// SampleBits says how exact the numbers of a lossless track are, and whether they
// are fractions (floating point). 0 bits means that nobody knows.
func (s Stream) SampleBits() (bits int, float bool) {
	raw, _ := strconv.Atoi(s.RawBits)
	switch strings.TrimSuffix(s.SampleFormat, "p") { // p only says how they are arranged
	case "flt":
		return 32, true
	case "dbl":
		return 64, true
	case "u8":
		return 8, false
	case "s16":
		return 16, false
	case "s32":
		switch {
		case raw > 0:
			return raw, false
		case s.Codec == "truehd" || s.Codec == "mlp" || s.Codec == "dts":
			return 24, false // the most they can have; ffmpeg only decodes them to 32
		}
		return 32, false
	case "s64":
		return 64, false
	}
	return 0, false
}
