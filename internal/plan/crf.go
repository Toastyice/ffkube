package plan

import (
	"strconv"
	"time"

	"github.com/Toastyice/ffkube/api/v1alpha1"
	"github.com/Toastyice/ffkube/internal/media"
)

// Part is a piece of the source. The zero value is all of it.
type Part struct{ Start, Length time.Duration }

func (p Part) args() []string {
	if p.Length == 0 {
		return nil
	}
	seconds := func(d time.Duration) string { return strconv.FormatFloat(d.Seconds(), 'f', 3, 64) }
	return []string{"-ss", seconds(p.Start), "-t", seconds(p.Length)}
}

// Scenes differ a lot, so many short samples are closer to the score of a whole film than
// a few long ones: in two films, 20 of 4 seconds were about 0.5 off, and 10 of 8 seconds up
// to 0.9. One step of the crf is about 1.
const (
	sampleLength = 4 * time.Second
	samplePer    = 2 * time.Minute // one for each of these
	minSamples   = 8
	maxSamples   = 20
)

// Samples returns the parts of a video that stand for all of it, or all of a short one.
func Samples(length time.Duration) []Part {
	n := min(max(int(length/samplePer), minSamples), maxSamples)
	if length < 2*time.Duration(n)*sampleLength {
		return []Part{{}}
	}
	var out []Part
	for i := range n {
		middle := length * time.Duration(2*i+1) / time.Duration(2*n)
		out = append(out, Part{Start: middle - sampleLength/2, Length: sampleLength})
	}
	return out
}

// crfRules returns the rules of the encoder block, or nil if it has none.
func crfRules(spec *v1alpha1.VideoSpec) *[]v1alpha1.CRFRule {
	switch {
	case spec.X265 != nil:
		return &spec.X265.CRF
	case spec.SVTAV1 != nil:
		return &spec.SVTAV1.CRF
	case spec.X264 != nil:
		return &spec.X264.CRF
	case spec.VP9 != nil:
		return &spec.VP9.CRF
	}
	return nil
}

// ProfileCRF returns the value that the rules have for this video.
func ProfileCRF(spec *v1alpha1.VideoSpec, video media.Stream) int32 {
	width, _ := video.ShownSize()
	return crfFor(*crfRules(spec), width)
}

// WithCRF returns the same profile with one crf for every video.
func WithCRF(spec *v1alpha1.TranscodeProfileSpec, crf int32) *v1alpha1.TranscodeProfileSpec {
	out := spec.DeepCopy()
	*crfRules(&out.Video) = []v1alpha1.CRFRule{{Value: crf}}
	return out
}

// NextCRF searches for the highest crf from lowest to highest whose score is at least
// target. scores has what was measured so far. It returns the crf to measure next, or
// with done the one to use; if none is good enough, that is lowest.
func NextCRF(scores map[int32]float64, start, lowest, highest int32, target float64) (crf int32, done bool) {
	if len(scores) == 0 {
		return min(max(start, lowest), highest), false
	}
	good, bad := lowest-1, highest+1 // the answer is good, once they are neighbours
	for c, score := range scores {
		if score < target {
			bad = min(bad, c)
		}
	}
	for c, score := range scores {
		if score >= target && c < bad {
			good = max(good, c)
		}
	}
	if bad-good <= 1 {
		return max(good, lowest), true
	}
	next := (good + bad) / 2
	if a, ok := scores[good]; ok {
		if b, ok := scores[bad]; ok {
			// Between two points, the scores are nearly a straight line.
			next = good + int32(float64(bad-good)*(a-target)/(a-b))
		}
	}
	return min(max(next, good+1), bad-1), false
}

// SampleArgs encodes only the video of one part, to a Matroska file.
func (p *Plan) SampleArgs(input, output string, part Part) []string {
	sample := *p
	sample.Outputs = p.Outputs[:1]
	sample.container = containers[v1alpha1.ContainerMKV]
	// The frames are compared by number, so none may be left out or doubled.
	sample.outputArgs = append([]string{"-fps_mode", "passthrough"}, p.outputArgs...)
	sample.inputArgs = append(part.args(), p.inputArgs...)
	return sample.Args(input, output)
}
