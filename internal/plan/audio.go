package plan

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/Toastyice/ffkube/api/v1alpha1"
	"github.com/Toastyice/ffkube/internal/media"
)

// audioCodec has what differs between the codecs a track can get.
type audioCodec struct {
	encoder     string
	maxChannels int
	// The highest bitrates in kbit/s. With more, the encoder stops or warns.
	perChannel, perTrack int
}

var audioCodecs = map[string]audioCodec{
	"aac":  {encoder: "aac", maxChannels: 8, perChannel: 264, perTrack: 2112},
	"opus": {encoder: "libopus", maxChannels: 8, perChannel: 256, perTrack: 2048},
	"ac3":  {encoder: "ac3", maxChannels: 6, perChannel: 640, perTrack: 640},
	"eac3": {encoder: "eac3", maxChannels: 6, perChannel: 6144, perTrack: 6144},
	"flac": {encoder: "flac", maxChannels: 8},
	"mp3":  {encoder: "libmp3lame", maxChannels: 2, perChannel: 320, perTrack: 320},
	"pcm":  {maxChannels: 64}, // the encoder depends on the track, see pcmFor
}

// audioRule returns what the profile wants a track to become, or nil to copy it.
func (p *Plan) audioRule(s media.Stream, spec v1alpha1.AudioSpec) *v1alpha1.AudioEncodeSpec {
	var rule *v1alpha1.AudioEncodeSpec
	switch l := spec.ConvertLossy; {
	case Lossless(s):
		rule = spec.ConvertLossless
	case l != nil && slices.Contains(l.From, v1alpha1.LossyAudioCodec(s.Codec)):
		rule = &l.AudioEncodeSpec
	}
	if rule == nil {
		return nil
	}
	already := rule.Codec == s.Codec
	if rule.Codec == "pcm" {
		// Discs have a form of their own, which hardly any program reads from a file.
		already = strings.HasPrefix(s.Codec, "pcm_") && s.Codec != "pcm_bluray" && s.Codec != "pcm_dvd" && p.container.stores(s)
	}
	if already && (rule.MaxChannels == 0 || s.Channels <= int(rule.MaxChannels)) {
		return nil // encoding it again would only lose quality or time
	}
	return rule
}

// audioTrack plans what becomes of a track that is kept.
func (p *Plan) audioTrack(s media.Stream, spec v1alpha1.AudioSpec) (Output, error) {
	if rule := p.audioRule(s, spec); rule != nil {
		if bits, float := s.SampleBits(); rule.Codec == "flac" && (float || bits > 24) {
			return p.tooExactForFLAC(s)
		}
		return encodeAudio(s, rule)
	}
	if !p.container.stores(s) {
		// Unlike with subtitles, a missing track would make the file useless.
		hint := "set audio.convertLossy"
		if Lossless(s) {
			hint = "set audio.convertLossless"
		}
		if p.container.audio != nil && !p.container.audioOnly { // else MKV does not help
			hint += " or use container: mkv"
		}
		return Output{}, fmt.Errorf("%w: %s cannot store %s; %s", ErrUnsupported, p.container.name, Describe(s), hint)
	}
	return copyOf(s, "kept as is"), nil
}

// tooExactForFLAC plans a track with more than 24 bits. ffmpeg's encoder would cut
// them off, and the original goes to the trash.
func (p *Plan) tooExactForFLAC(s media.Stream) (Output, error) {
	const why = "its samples have more than 24 bits, and flac would cut them off"
	if p.container.audioOnly {
		return Output{}, fmt.Errorf("%w: cannot convert %s: %s", ErrUnsupported, Describe(s), why)
	}
	if !p.container.stores(s) {
		return Output{}, fmt.Errorf("%w: cannot convert %s: %s; use another codec in audio.convertLossless, such as pcm in container mkv or mov", ErrUnsupported, Describe(s), why)
	}
	p.Warning = append(p.Warning, fmt.Sprintf("%s is copied: %s", Describe(s), why))
	return copyOf(s, "kept as is, "+why), nil
}

// pcmFor names the kind of PCM that keeps every bit of a track. Lossy codecs have
// no number of bits, and 24 are more than anyone can hear.
func pcmFor(s media.Stream) (string, error) {
	if !Lossless(s) {
		return "pcm_s24le", nil
	}
	switch bits, float := s.SampleBits(); {
	case float && bits > 32:
		return "pcm_f64le", nil
	case float:
		return "pcm_f32le", nil
	case bits == 0:
		return "pcm_s24le", nil // ffprobe always knows it for a track that it can decode
	case bits <= 16:
		return "pcm_s16le", nil
	case bits <= 24:
		return "pcm_s24le", nil
	case bits <= 32:
		return "pcm_s32le", nil
	default:
		return "", fmt.Errorf("%w: %s has %d bits per sample, more than pcm can keep here", ErrUnsupported, Describe(s), bits)
	}
}

// withoutStereo returns the first surround track of each language that has no
// stereo track.
func withoutStereo(audio []Output) []int {
	channels := func(o Output) int {
		if o.Copied() {
			return o.Source.Channels
		}
		return o.Channels
	}
	done := map[string]bool{} // by language
	for _, o := range audio {
		if n := channels(o); (n == 1 || n == 2) && !special(o.Source) {
			done[o.Source.Language()] = true
		}
	}
	var out []int
	for i, o := range audio {
		if lang := o.Source.Language(); channels(o) > 2 && !special(o.Source) && !done[lang] {
			done[lang] = true
			out = append(out, i)
		}
	}
	return out
}

// special reports whether a track is something else than the normal sound of the
// film. Many files say so only in the title.
func special(s media.Stream) bool {
	for _, flag := range []string{"comment", "visual_impaired", "karaoke"} {
		if s.Disposition[flag] == 1 {
			return true
		}
	}
	title := strings.ToLower(s.Tags["title"])
	return slices.ContainsFunc([]string{"comment", "kommentar", "descri", "deskri"}, // audio description
		func(word string) bool { return strings.Contains(title, word) })
}

func stereoOf(s media.Stream, spec *v1alpha1.AudioStereoSpec) (Output, error) {
	o, err := encodeAudio(s, &v1alpha1.AudioEncodeSpec{Codec: spec.Codec, Bitrate: spec.Bitrate, MaxChannels: 2})
	// The title of the original often names its codec and channels.
	o.Args = append(o.Args, "-metadata:s:{n}", "title=Stereo")
	o.Default = new(false)
	o.Reason = "added stereo version"
	return o, err
}

// encodeAudio plans a track that is not copied.
func encodeAudio(s media.Stream, rule *v1alpha1.AudioEncodeSpec) (Output, error) {
	codec, ok := audioCodecs[rule.Codec]
	if !ok {
		return Output{}, fmt.Errorf("%w: unknown audio codec %q", ErrUnsupported, rule.Codec)
	}
	result := rule.Codec
	if rule.Codec == "pcm" {
		var err error
		if result, err = pcmFor(s); err != nil {
			return Output{}, err
		}
		codec.encoder = result
	}
	most := codec.maxChannels
	if rule.MaxChannels > 0 {
		most = min(most, int(rule.MaxChannels))
	}
	reason := "lossless"
	if !Lossless(s) {
		reason = "codec is in audio.convertLossy"
	}
	var args []string
	channels := s.Channels
	layout := ""
	if channels > most {
		channels = most
		layout = map[int]string{2: "stereo", 6: "5.1", 8: "7.1"}[most]
		reason += ", mixed down to " + layout
	} else if rule.Codec == "opus" {
		layout, channels = opusLayout(s)
	} else if most == 6 && channels == 6 && !slices.Contains([]string{"", "unknown", "5.1", "5.1(side)"}, s.ChannelLayout) {
		// AC-3 and E-AC-3 have no other layout with 6 channels, for example one
		// without a bass channel. ffmpeg would then drop a channel.
		layout = "5.1"
	}
	if layout != "" {
		args = append(args, "-filter:{n}", mixTo(layout))
	}
	if codec.perTrack > 0 { // flac and pcm have no bitrate
		rate := rule.Bitrate
		if channels > 2 && rule.SurroundBitrate != "" {
			rate = rule.SurroundBitrate
		}
		highest := min(codec.perTrack, codec.perChannel*max(channels, 1))
		kbit, err := strconv.Atoi(strings.TrimSuffix(rate, "k"))
		if err != nil || kbit > highest {
			kbit = highest
		}
		args = append(args, "-b:{n}", fmt.Sprintf("%dk", kbit))
	}
	return Output{
		Source: s, Encoder: codec.encoder, Codec: result, Channels: channels,
		Args: args, Reason: reason, ClearTag: staleTags(s), layout: layout,
	}, nil
}

// mixTo returns the filter for another arrangement of speakers. Without the limit, ffmpeg
// adds up the channels at full volume for some codecs, and loud scenes are distorted.
func mixTo(layout string) string { return "aresample=out_chlayout=" + layout + ":rematrix_maxval=1" }

func (o *Output) mix() string {
	if o.layout == "" {
		return ""
	}
	return mixTo(o.layout)
}

// opusLayout names the arrangement of speakers that a track gets. Opus knows only
// one for each number of channels. DTS and TrueHD often have another, with the rear
// speakers called side speakers, and the encoder then refuses to start.
func opusLayout(s media.Stream) (layout string, channels int) {
	switch s.ChannelLayout {
	case "mono", "stereo", "3.0", "quad", "5.0", "5.1", "6.1", "7.1":
		return s.ChannelLayout, s.Channels
	case "quad(side)":
		return "quad", 4
	case "5.0(side)":
		return "5.0", 5
	}
	// Nothing gets lost in a larger one; speakers without a sound stay silent.
	switch {
	case s.Channels == 0:
		return "", 0 // the file does not say
	case s.Channels == 1:
		return "mono", 1
	case s.Channels == 2:
		return "stereo", 2
	case s.Channels <= 6:
		return "5.1", 6
	}
	return "7.1", 8
}
