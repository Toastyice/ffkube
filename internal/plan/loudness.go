package plan

import (
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/Toastyice/ffkube/api/v1alpha1"
	"github.com/Toastyice/ffkube/internal/media"
)

const (
	// Peaks stay this far below the point of distortion, in dB. The codecs add some: in a
	// test up to 1.6.
	highestPeak = -2.0
	// With peaks: Limit, the loudest moments lose at most this much. With more, a film
	// sounds flat.
	mostLimiting = 10.0
	// Nobody hears a smaller difference, in LU.
	sameLoudness = 1.0
	// The encoder changes the loudness a little, too.
	loudnessTolerance = 2.0
)

// level brings a converted track to the loudness of the profile. Lossless results keep every
// bit instead. Until the track is measured, it only notes that this is missing.
func (p *Plan) level(o *Output, spec *v1alpha1.AudioLoudnessSpec) {
	if spec == nil || o.Copied() || audioCodecs[o.Codec].perTrack == 0 {
		return
	}
	measured, ok := o.Source.Loudness[o.layout]
	if !ok {
		o.unmeasured = true
		return
	}
	if measured.Silent() {
		return
	}
	want := float64(spec.Target) - measured.Average
	room := max(highestPeak-measured.Peak, 0)
	limit := spec.Peaks == v1alpha1.PeaksLimit
	if limit {
		room += mostLimiting
	}
	gain := min(want, room)
	if want-gain > sameLoudness {
		hint := "; peaks: Limit gets closer"
		if limit {
			hint = ""
		}
		p.Warning = append(p.Warning, fmt.Sprintf("%s gets %.0f instead of %d LUFS, because its loudest moments would be distorted%s",
			o.describeResult(), measured.Average+gain, spec.Target, hint))
	}
	if math.Abs(gain) < 0.1 {
		return
	}
	filters := []string{fmt.Sprintf("volume=%.1fdB", gain)}
	limited := limit && measured.Peak+gain > highestPeak
	if limited {
		// Without latency, the sound would come 5 ms late.
		filters = append(filters, fmt.Sprintf("alimiter=limit=%.4f:level=disabled:latency=1", math.Pow(10, highestPeak/20)))
	}
	o.addFilter(strings.Join(filters, ","))
	o.Reason += fmt.Sprintf(", volume %+.1f dB", gain)
	o.ClearTag = append(o.ClearTag, loudnessTags(o.Source)...)
	o.loudest, o.quietest = measured.Average+gain+loudnessTolerance, measured.Average+gain-loudnessTolerance
	if limited {
		o.quietest -= mostLimiting
	}
	o.leveled = true
}

func (o *Output) addFilter(filter string) {
	o.Args = slices.Clone(o.Args)
	if i := slices.Index(o.Args, "-filter:{n}"); i >= 0 {
		o.Args[i+1] += "," + filter
		return
	}
	o.Args = append(o.Args, "-filter:{n}", filter)
}

func (o *Output) describeResult() string {
	if o.Channels != o.Source.Channels {
		return fmt.Sprintf("%s, mixed to %d channels,", Describe(o.Source), o.Channels)
	}
	return Describe(o.Source)
}

// loudnessTags returns the notes for players about how to change the volume. They are
// wrong after ffkube has changed it.
func loudnessTags(s media.Stream) []string {
	var tags []string
	for k := range s.Tags {
		if loudnessTag(k) {
			tags = append(tags, k)
		}
	}
	slices.Sort(tags)
	return tags
}

func loudnessTag(name string) bool {
	name = strings.ToUpper(name)
	return strings.HasPrefix(name, "REPLAYGAIN_") || strings.HasPrefix(name, "R128_") || strings.HasPrefix(name, "ITUNNORM")
}

// Unmeasured returns the numbers of the outputs whose loudness must be known before the
// profile can be applied completely.
func (p *Plan) Unmeasured() []int { return p.outputs(func(o Output) bool { return o.unmeasured }) }

// Leveled returns the numbers of the outputs whose volume changes.
func (p *Plan) Leveled() []int { return p.outputs(func(o Output) bool { return o.leveled }) }

func (p *Plan) outputs(match func(Output) bool) []int {
	var out []int
	for i, o := range p.Outputs {
		if match(o) {
			out = append(out, i)
		}
	}
	return out
}

// SourceLoudnessArgs measures the source of these outputs, mixed as in the result.
func (p *Plan) SourceLoudnessArgs(input string, outputs []int) []string {
	return loudnessArgs(input, outputs, func(i int) (int, string) { return p.Outputs[i].Source.Index, p.Outputs[i].mix() })
}

// ResultLoudnessArgs measures the same outputs in the finished file.
func (p *Plan) ResultLoudnessArgs(encoded string, outputs []int) []string {
	return loudnessArgs(encoded, outputs, func(i int) (int, string) { return i, "" })
}

// loudnessArgs measures all tracks at once, so that a large file is read only once.
func loudnessArgs(input string, outputs []int, stream func(int) (index int, filter string)) []string {
	var graph, maps []string
	for _, i := range outputs {
		index, filter := stream(i)
		if filter != "" {
			filter += ","
		}
		n := strconv.Itoa(i)
		graph = append(graph, fmt.Sprintf("[0:%d]%sebur128@t%s=peak=true:framelog=quiet[m%s]", index, filter, n, n))
		maps = append(maps, "-map", "[m"+n+"]")
	}
	args := []string{"-hide_banner", "-nostdin", "-v", "info", "-nostats", "-protocol_whitelist", "file", "-i", "file:" + input,
		"-filter_complex", strings.Join(graph, ";")}
	return append(append(args, maps...), "-f", "null", "-")
}

// SetLoudness notes what was measured with SourceLoudnessArgs, for the next Build.
func (p *Plan) SetLoudness(info *media.Info, measured map[int]media.Loudness) error {
	for _, i := range p.Unmeasured() {
		l, ok := measured[i]
		if !ok {
			return fmt.Errorf("the loudness of %s is not known", Describe(p.Outputs[i].Source))
		}
		for j := range info.Streams {
			s := &info.Streams[j]
			if s.Index != p.Outputs[i].Source.Index {
				continue
			}
			if s.Loudness == nil {
				s.Loudness = map[string]media.Loudness{}
			}
			s.Loudness[p.Outputs[i].layout] = l
		}
	}
	return nil
}

// CheckLoudness compares the finished file with the plan.
func (p *Plan) CheckLoudness(measured map[int]media.Loudness) error {
	for _, i := range p.Leveled() {
		o := p.Outputs[i]
		l, ok := measured[i]
		if !ok {
			return fmt.Errorf("the loudness of %s is not known", o.describeResult())
		}
		if l.Average < o.quietest || l.Average > o.loudest {
			return fmt.Errorf("%s has %.1f LUFS, expected %.1f to %.1f", o.describeResult(), l.Average, o.quietest, o.loudest)
		}
	}
	return nil
}
