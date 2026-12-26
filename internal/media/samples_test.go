package media

import "testing"

func TestSampleBits(t *testing.T) {
	for _, tc := range []struct {
		codec, format, raw string
		bits               int
		float              bool
	}{
		{"pcm_u8", "u8", "", 8, false},
		{"pcm_s16le", "s16", "", 16, false},
		{"flac", "s16", "16", 16, false},
		{"flac", "s32", "24", 24, false},
		{"flac", "s32", "32", 32, false},
		{"alac", "s32p", "24", 24, false},
		{"pcm_s32le", "s32", "32", 32, false},
		{"unheard", "s32", "", 32, false}, // rather too many than too few
		{"truehd", "s32", "24", 24, false},
		{"truehd", "s32", "", 24, false},
		{"dts", "s32p", "", 24, false},
		{"pcm_f32le", "flt", "", 32, true},
		{"wavpack", "fltp", "32", 32, true},
		{"pcm_f64le", "dbl", "", 64, true},
		{"pcm_s64le", "s64", "", 64, false},
		{"flac", "", "", 0, false},
	} {
		s := Stream{Codec: tc.codec, SampleFormat: tc.format, RawBits: tc.raw}
		if bits, float := s.SampleBits(); bits != tc.bits || float != tc.float {
			t.Errorf("%s %s %s: got %d, %v", tc.codec, tc.format, tc.raw, bits, float)
		}
	}
}
