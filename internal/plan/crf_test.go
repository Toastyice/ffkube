package plan

import (
	"math"
	"testing"
	"time"
)

// For every start, target and kind of video, the search must find what trying all values
// would, without trying many.
func TestNextCRF(t *testing.T) {
	const lowest, highest = 16, 40
	for name, score := range map[string]func(crf int32) float64{
		"line":       func(c int32) float64 { return 110 - float64(c) },
		"steep end":  func(c int32) float64 { return 100 - math.Pow(float64(c-10), 2)/20 },
		"never good": func(int32) float64 { return 40 },
		"always":     func(int32) float64 { return 99.5 },
	} {
		for start := int32(10); start <= 45; start++ {
			for target := 70.0; target < 99; target++ {
				want := int32(lowest)
				for c := int32(lowest); c <= highest; c++ {
					if score(c) >= target {
						want = c
					}
				}
				scores := map[int32]float64{}
				crf, done := NextCRF(scores, start, lowest, highest, target)
				for !done {
					if _, again := scores[crf]; again || crf < lowest || crf > highest || len(scores) > 6 {
						t.Fatalf("%s from %d to %v: tries %d after %v", name, start, target, crf, scores)
					}
					scores[crf] = score(crf)
					crf, done = NextCRF(scores, 0, lowest, highest, target)
				}
				if _, measured := scores[crf]; crf != want || !measured {
					t.Fatalf("%s from %d to %v: got %d, want %d, %v", name, start, target, crf, want, scores)
				}
			}
		}
	}
	// A higher crf can measure better by chance. The careful answer is the lower one.
	if crf, done := NextCRF(map[int32]float64{20: 96, 21: 94, 22: 95}, 0, 16, 28, 95); crf != 20 || !done {
		t.Errorf("uneven scores: %d, %v", crf, done)
	}
}

func TestSamples(t *testing.T) {
	for _, tc := range []struct {
		length time.Duration
		want   int
	}{{0, 1}, {63 * time.Second, 1}, {64 * time.Second, minSamples}, {10 * time.Minute, minSamples}, {24 * time.Minute, 12}, {3 * time.Hour, maxSamples}} {
		parts := Samples(tc.length)
		if len(parts) != tc.want {
			t.Errorf("%s: %d samples, want %d", tc.length, len(parts), tc.want)
		}
		if len(parts) == 1 {
			if parts[0] != (Part{}) {
				t.Errorf("%s: %v is not the whole video", tc.length, parts)
			}
			continue
		}
		end := time.Duration(0)
		for _, p := range parts {
			if p.Start < end || p.Length != sampleLength {
				t.Errorf("%s: %v", tc.length, parts)
			}
			end = p.Start + p.Length
		}
		if end > tc.length || parts[0].Start != tc.length-end {
			t.Errorf("%s: not centred: %v", tc.length, parts)
		}
	}
}
