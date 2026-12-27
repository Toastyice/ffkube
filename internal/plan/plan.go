// Package plan decides what to do with a file. It is pure: it neither reads
// files nor runs programs, so every rule can be tested without media.
package plan

import (
	"cmp"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/Toastyice/ffkube/api/v1alpha1"
	"github.com/Toastyice/ffkube/internal/media"
)

// ErrUnsupported means the file can never be converted with this profile.
var ErrUnsupported = errors.New("unsupported input")

// Output describes one stream of the result.
type Output struct {
	Source   media.Stream
	Encoder  string   // "copy" or an ffmpeg encoder
	Codec    string   // codec expected in the result
	Args     []string // {n} stands for the number of this stream in the result
	Reason   string
	ClearTag []string
	Language string // expected in the result
	Channels int    // expected in the result of converted audio; 0 means unknown
	Default  *bool  // whether players start with this track; nil leaves the mark as it is

	layout            string // that converted audio is mixed to; empty if it keeps its own
	unmeasured        bool   // see level
	leveled           bool
	quietest, loudest float64 // allowed in the result, in LUFS
}

func (o Output) Copied() bool { return o.Encoder == "copy" }

type Plan struct {
	// Move means: put the file into the output unchanged.
	Move   bool
	Reason string

	Outputs []Output
	Dropped []string // human-readable
	Warning []string

	Width        int // of the resulting video
	Height       int
	Scaled       bool // to a smaller size
	Cropped      bool // black bars are cut off
	Denoised     bool
	ToneMapped   bool // from HDR to normal colours
	Deinterlaced bool
	Progressive  bool   // the result must not be marked as interlaced
	PixelFormat  string // expected in the result; empty if it is not checked
	Unchanged    bool   // every pixel must be the same as in the source
	Lossless     bool   // and that must be proven, see SourceHashArgs
	AudioOnly    bool   // the first output is the audio, and any others are covers
	tags         []string
	clearTags    []string
	tagsInTrack  bool
	tagFile      string  // see WithTagFile
	frames       float64 // of the result, for each one of the source
	picture      media.Area
	filter       string // changes the picture; empty if it stays
	container    container
	// What the encoder needs besides the options of its stream, see encoding.
	inputArgs, outputArgs []string
}

// Frames is how many video frames the result should have. It can differ by one or
// two at the end if the rate changes.
func (p *Plan) Frames(source int64) int64 { return int64(math.Round(float64(source) * p.frames)) }

// Extension of the result, with a dot. Empty if the file is moved unchanged.
func (p *Plan) Extension() string { return p.container.extension }

// Video is always the first output, except with AudioOnly.
func (p *Plan) Video() Output { return p.Outputs[0] }

type Options struct {
	// Threads is how many the video encoder may use, and must be set.
	Threads int
}

// MainVideo returns the one video stream that is not a cover picture.
func MainVideo(info *media.Info) (media.Stream, error) {
	videos := info.OfType("video")
	if len(videos) > 1 {
		// Some tools store cover art without marking it as such.
		videos = slices.DeleteFunc(videos, picture)
	}
	if len(videos) != 1 {
		hint := ""
		if len(videos) == 0 && len(info.OfType("audio")) > 0 {
			hint = "; for files with only audio, use container opus, m4a, mp3 or flac"
		}
		return media.Stream{}, fmt.Errorf("%w: found %d video streams, need exactly 1%s", ErrUnsupported, len(videos), hint)
	}
	return videos[0], nil
}

// ChecksPictures reports whether the profile wants to know if a video is really
// interlaced, whatever its label says. An empty setting does not.
func ChecksPictures(spec *v1alpha1.VideoSpec) bool {
	return spec.Interlaced == v1alpha1.InterlacedRefuse || spec.Interlaced == v1alpha1.InterlacedDeinterlace
}

// Build applies the profile to a probed file.
func Build(info *media.Info, spec *v1alpha1.TranscodeProfileSpec, opt Options) (*Plan, error) {
	if spec.Container.AudioOnly() {
		return buildAudio(info, spec)
	}
	video, err := MainVideo(info)
	if err != nil {
		return nil, err
	}
	if video.Width <= 0 || video.Height <= 0 {
		return nil, fmt.Errorf("%w: video has no dimensions", ErrUnsupported)
	}

	if why := skipReason(info, video, spec); why != "" {
		return &Plan{Move: true, Reason: why}, nil
	}

	if spec.Video.Copy != nil && nothingToDo(info, video, spec) {
		return &Plan{Move: true, Reason: "already " + containers[spec.Container].name + ", and the profile changes nothing"}, nil
	}

	switch hdr := video.HDR(); {
	case spec.Video.Copy != nil:
		// The data is copied with the video. checkOutput looks for it in the result.
	case toneMaps(video, &spec.Video):
		if err := checkToneMap(video); err != nil {
			return nil, err
		}
	case hdr == media.HDR10 && spec.Video.HDR != v1alpha1.HDRKeep:
		return nil, fmt.Errorf("%w: the video is HDR10, and the profile does not have hdr: Keep or ToneMap", ErrUnsupported)
	case hdr != "" && hdr != media.HDR10:
		// Encoding would lose data and leave wrong colours, while the original
		// goes to the trash. For HDR10+, ffmpeg does not even print a warning.
		return nil, fmt.Errorf("%w: the video is %s, which ffkube cannot keep in a conversion", ErrUnsupported, hdr)
	}

	checked := ChecksPictures(&spec.Video)
	fields := unchecked(video)
	if checked {
		fields = scanOf(video)
	}
	if fields.interlaced && spec.Video.Interlaced != v1alpha1.InterlacedDeinterlace {
		return nil, fmt.Errorf("%w: the video is interlaced, and the profile does not have interlaced: Deinterlace", ErrUnsupported)
	}
	if d := spec.Video.Deinterlace; fields.interlaced && d != nil && d.Output == v1alpha1.DeinterlaceRestoreFilm && (!fields.film || !ntscRate(video)) {
		// Removing every fifth frame would ruin it.
		return nil, fmt.Errorf("%w: the video is interlaced, but was not made from film like an NTSC DVD; deinterlace.output: RestoreFilm cannot convert it", ErrUnsupported)
	}
	if fields.interlaced && video.Rotated() {
		// ffmpeg turns the picture first, and then the lines are no longer lines.
		return nil, fmt.Errorf("%w: the video is interlaced and also rotated", ErrUnsupported)
	}

	format, ok := containers[spec.Container]
	if !ok {
		return nil, fmt.Errorf("%w: unknown container %q", ErrUnsupported, spec.Container)
	}
	area, _ := pictureOf(video, &spec.Video, fields.warning != "")
	result, _ := resultSize(area.Width, area.Height, int(spec.Video.MaxWidth))
	fps := frameRate(video)
	if fields.interlaced {
		_, n := fields.deinterlace(spec.Video.Deinterlace)
		fps *= n
	}
	enc, err := encodingFor(&spec.Video, video, format, result, cmp.Or(fps, 25), opt)
	if err != nil {
		return nil, err
	}
	p := &Plan{Progressive: checked, frames: 1, container: format}
	if fields.warning != "" && !enc.unchanged { // else it stays interlaced, and that is fine
		p.Warning = append(p.Warning, fields.warning)
	}
	p.addVideo(video, enc, &spec.Video, fields)
	if err := p.addAudio(info.OfType("audio"), spec.Audio); err != nil {
		return nil, err
	}
	if err := p.addSubtitles(info.OfType("subtitle"), spec.Subtitles); err != nil {
		return nil, err
	}
	if p.Cropped {
		p.warnAboutSubtitles()
	}
	for _, s := range info.Streams {
		switch {
		case s.Type == "attachment" && spec.Attachments == v1alpha1.AttachmentsKeep && !format.attachments:
			p.drop(s, format.name+" cannot store it")
		case s.Type == "attachment" && spec.Attachments == v1alpha1.AttachmentsKeep:
			p.Outputs = append(p.Outputs, copyOf(s, "attachment"))
		case s.Type == "attachment":
			p.drop(s, "attachments are removed")
		case s.Type == "video" && s.Index != video.Index:
			p.drop(s, "cover art")
		case s.Type != "video" && s.Type != "audio" && s.Type != "subtitle":
			p.drop(s, "not video, audio or subtitles")
		}
	}
	p.setLanguages()
	return p, nil
}

// setLanguages decides which language each track has in the result.
func (p *Plan) setLanguages() {
	for i := range p.Outputs {
		o := &p.Outputs[i]
		o.Language = o.Source.Language()
		if _, ok := p.container.languageCode(o.Language); !ok {
			p.Warning = append(p.Warning, fmt.Sprintf("%s loses its language, because %s cannot store %q", Describe(o.Source), p.container.name, o.Language))
			o.Language = "und"
		}
	}
}

func picture(s media.Stream) bool { return s.Codec == "mjpeg" || s.Codec == "png" || s.Codec == "bmp" }

func copyOf(s media.Stream, reason string) Output {
	return Output{Source: s, Encoder: "copy", Codec: s.Codec, Reason: reason}
}

func (p *Plan) drop(s media.Stream, why string) {
	p.Dropped = append(p.Dropped, fmt.Sprintf("%s: %s", Describe(s), why))
}

func (p *Plan) addVideo(s media.Stream, enc encoding, spec *v1alpha1.VideoSpec, fields scan) {
	p.PixelFormat, p.inputArgs, p.outputArgs = enc.pixelFormat, enc.inputArgs, enc.outputArgs
	p.Lossless = enc.lossless
	if enc.unchanged {
		p.Unchanged, p.Progressive = true, false
		p.Width, p.Height = s.Width, s.Height
		o := Output{Source: s, Encoder: enc.encoder, Codec: enc.codec, Args: enc.args, Reason: enc.reason}
		if !o.Copied() {
			o.ClearTag = staleTags(s)
		}
		p.Outputs = append(p.Outputs, o)
		return
	}
	maxWidth := int(spec.MaxWidth)
	p.picture, p.Cropped = pictureOf(s, spec, fields.warning != "")
	width, height := p.picture.Width, p.picture.Height
	args, reason := enc.args, enc.reason
	result, scaled := resultSize(width, height, maxWidth)
	p.Width, p.Height, p.Scaled = result.width, result.height, scaled
	var filters []string
	if fields.interlaced {
		p.Deinterlaced = true
		var filter string
		filter, p.frames = fields.deinterlace(spec.Deinterlace)
		filters = append(filters, filter) // before the size changes
		reason += ", deinterlaced"
	}
	if p.Cropped {
		filters = append(filters, fmt.Sprintf("crop=%d:%d:%d:%d", width, height, p.picture.X, p.picture.Y))
		reason += ", black bars cut off"
	}
	switch {
	case scaled:
		filters = append(filters, fmt.Sprintf("scale=%d:-2", maxWidth))
		reason += fmt.Sprintf(", scaled to %d", maxWidth)
	case width%2 != 0 || height%2 != 0:
		// The encoder needs even sizes. This costs one line of pixels.
		filters = append(filters, "crop=trunc(iw/2)*2:trunc(ih/2)*2:0:0")
		reason += ", cropped to an even size"
	}
	if filter := denoisers[spec.Denoise]; filter != "" {
		p.Denoised = true
		filters = append(filters, filter) // a smaller size has less noise already
		reason += ", less noise"
	}
	if p.ToneMapped = toneMaps(s, spec); p.ToneMapped {
		filters = append(filters, toneMapFilter(s, enc.pixelFormat)) // slow, so after the size is smaller
		reason += ", HDR turned into normal colours"
	}
	p.filter = strings.Join(filters, ",")
	if p.Progressive {
		// Without this, a wrong label of the source would be copied.
		filters = append(filters, "setfield=prog")
	}
	if len(filters) > 0 {
		args = append(args, "-vf", strings.Join(filters, ","))
	}
	p.Outputs = append(p.Outputs, Output{
		Source: s, Encoder: enc.encoder, Codec: enc.codec, Args: args, Reason: reason, ClearTag: staleTags(s),
	})
}

// LosesParameterSets reports whether a copy of the video would become unreadable if
// its parameter sets change on the way: the settings that a player needs for
// decoding. With the tag hvc1, only those at the start of the file are kept.
func (p *Plan) LosesParameterSets() bool {
	return p.container.videoTags[p.Video().Source.Codec] == "hvc1"
}

// KeepVideo returns the same plan with the original video stream copied.
func (p *Plan) KeepVideo(reason string) *Plan {
	c := *p
	c.Outputs = slices.Clone(p.Outputs)
	enc, _ := copyVideo(p.Outputs[0].Source, p.container) // for the error, see CopyProblem
	c.Outputs[0] = copyOf(p.Outputs[0].Source, reason)
	c.Outputs[0].Args = enc.args
	c.Outputs[0].Language = p.Outputs[0].Language
	// A copy keeps the stored size, also if the video is to be turned for display.
	c.Width, c.Height = p.Outputs[0].Source.Width, p.Outputs[0].Source.Height
	c.frames = 1
	c.Scaled, c.Cropped, c.Denoised, c.ToneMapped, c.Deinterlaced, c.Progressive, c.PixelFormat = false, false, false, false, false, false, ""
	c.Unchanged, c.inputArgs, c.outputArgs = true, enc.inputArgs, enc.outputArgs
	return &c
}

func (p *Plan) addAudio(streams []media.Stream, spec v1alpha1.AudioSpec) error {
	keep, drop := byLanguage(streams, spec.KeepLanguages)
	if len(keep) == 0 && len(drop) > 0 {
		msg := fmt.Sprintf("no audio track is tagged %s", strings.Join(spec.KeepLanguages, " or "))
		if spec.WhenNoMatch == v1alpha1.NoMatchFail {
			return fmt.Errorf("%w: %s", ErrUnsupported, msg)
		}
		p.Warning = append(p.Warning, msg+"; keeping all audio")
		keep, drop = streams, nil
	}
	if len(streams) == 0 {
		p.Warning = append(p.Warning, "the file has no audio")
	}
	var audio []Output
	for _, s := range keep {
		o, err := p.audioTrack(s, spec)
		if err != nil {
			return err
		}
		audio = append(audio, o)
	}
	first := len(p.Outputs)
	missing := withoutStereo(audio)
	for i, o := range audio {
		p.level(&o, spec.Loudness)
		p.Outputs = append(p.Outputs, o)
		if spec.AddStereo != nil && slices.Contains(missing, i) {
			extra, err := stereoOf(o.Source, spec.AddStereo)
			if err != nil {
				return err
			}
			p.level(&extra, spec.Loudness)
			p.Outputs = append(p.Outputs, extra)
		}
	}
	setDefault(p.Outputs[first:], spec.DefaultLanguages, suitsAudio)
	for _, s := range drop {
		p.drop(s, "language not in the profile")
	}
	return nil
}

func (p *Plan) addSubtitles(streams []media.Stream, spec v1alpha1.SubtitleSpec) error {
	first := len(p.Outputs)
	keep, drop := byLanguage(streams, spec.KeepLanguages)
	for _, s := range keep {
		switch {
		case slices.Contains(p.container.subtitles, s.Codec):
			p.Outputs = append(p.Outputs, copyOf(s, "kept as is"))
		case slices.Contains(p.container.textSubtitles, s.Codec):
			p.Outputs = append(p.Outputs, Output{
				Source: s, Encoder: p.container.textEncoder, Codec: p.container.textCodec,
				Reason: p.container.name + " cannot store " + s.Codec, ClearTag: staleTags(s),
			})
			if s.Codec == "ass" || s.Codec == "ssa" {
				p.Warning = append(p.Warning, fmt.Sprintf(
					"%s loses fonts and positions in %s, and of overlapping lines only the newest is shown", Describe(s), p.container.name))
			}
		case spec.WhenUnsupported == v1alpha1.UnsupportedFail:
			return fmt.Errorf("%w: %s cannot store %s, and the profile has subtitles.whenUnsupported: Fail",
				ErrUnsupported, p.container.name, Describe(s))
		default:
			p.drop(s, p.container.name+" cannot store it")
			p.Warning = append(p.Warning, fmt.Sprintf("%s was removed, because %s cannot store it", Describe(s), p.container.name))
		}
	}
	setDefault(p.Outputs[first:], spec.DefaultLanguages, suitsSubtitles)
	for _, s := range drop {
		p.drop(s, "language not in the profile")
	}
	return nil
}

func byLanguage(streams []media.Stream, languages []string) (keep, drop []media.Stream) {
	if len(languages) == 0 {
		return streams, nil
	}
	for _, s := range streams {
		if slices.ContainsFunc(languages, func(l string) bool { return media.NormalizeLanguage(l) == s.Language() }) {
			keep = append(keep, s)
		} else {
			drop = append(drop, s)
		}
	}
	return keep, drop
}

// Lossless decides from codec and profile. DTS is lossless only as
// DTS-HD Master Audio.
func Lossless(s media.Stream) bool {
	switch s.Codec {
	case "flac", "alac", "truehd", "mlp", "wavpack", "tta", "ape":
		return true
	case "dts":
		return strings.HasPrefix(s.Profile, "DTS-HD MA")
	}
	return strings.HasPrefix(s.Codec, "pcm_")
}

// staleTags finds per-track statistics written by mkvmerge. They describe
// the source and would be wrong after encoding.
func staleTags(s media.Stream) []string {
	var tags []string
	for k := range s.Tags {
		name, _, _ := strings.Cut(strings.ToUpper(k), "-")
		switch name {
		case "BPS", "NUMBER_OF_FRAMES", "NUMBER_OF_BYTES",
			"_STATISTICS_TAGS", "_STATISTICS_WRITING_APP", "_STATISTICS_WRITING_DATE_UTC":
			tags = append(tags, k)
		}
	}
	slices.Sort(tags)
	return tags
}

// Args returns the complete ffmpeg command line without the program name.
// Tracks are always selected by index, never by a pattern that might match
// nothing.
func (p *Plan) Args(input, output string) []string {
	args := []string{"-hide_banner", "-nostdin", "-y", "-v", "warning", "-nostats", "-progress", "pipe:1",
		"-protocol_whitelist", "file"} // a crafted file must not open network addresses
	args = append(args, p.inputArgs...)
	args = append(args, "-i", "file:"+input)
	if p.AudioOnly {
		return p.audioArgs(args, output)
	}
	for _, o := range p.Outputs {
		args = append(args, "-map", "0:"+strconv.Itoa(o.Source.Index))
	}
	args = append(args, "-map_metadata", "0", "-map_chapters", "0")
	for i, o := range p.Outputs {
		// Set per stream: a general "-c copy" plus overrides makes ffmpeg
		// print warnings that would hide real ones.
		n := strconv.Itoa(i)
		args = append(args, "-c:"+n, o.Encoder)
		for _, a := range o.Args {
			args = append(args, strings.ReplaceAll(a, "{n}", n))
		}
		if o.Default != nil && *o.Default {
			args = append(args, "-disposition:"+n, "+default")
		} else if o.Default != nil {
			args = append(args, "-disposition:"+n, "-default")
		}
		for _, t := range o.ClearTag {
			args = append(args, "-metadata:s:"+n, t+"=")
		}
		if p.container.language != nil {
			code, _ := p.container.languageCode(o.Language)
			args = append(args, "-metadata:s:"+n, "language="+code)
		}
		if tag := p.container.videoTags[o.Codec]; tag != "" {
			args = append(args, "-tag:"+n, tag)
		}
	}
	args = append(args, p.container.args...)
	args = append(args, p.outputArgs...)
	return append(args, "-f", p.container.muxer, "file:"+output)
}

// ScoreArgs compares the encoded file with its source and writes the VMAF score
// of every nth frame to table. Both videos must have the same number of frames:
// they are paired by number, because the two containers round times differently. If
// encoded is a sample, part says of what.
func (p *Plan) ScoreArgs(input string, part Part, encoded, table string, nth int32, threads int) []string {
	const oneByOne = "settb=1/1000,setpts=N*1000"
	// The source gets the size and format of the result, as when encoding.
	source := "format=" + p.PixelFormat + "," + oneByOne
	if p.filter != "" {
		source = p.filter + "," + source
	}
	graph := fmt.Sprintf("[0:v:0]format=%s,%s[new];[1:%d]%s[old];[new][old]libvmaf=n_threads=%d:n_subsample=%d:log_fmt=csv:log_path=%s",
		p.PixelFormat, oneByOne, p.Video().Source.Index, source, max(threads, 1), nth, escapeFilter(table))
	args := []string{"-hide_banner", "-nostdin", "-v", "warning", "-nostats", "-progress", "pipe:1",
		"-protocol_whitelist", "file", "-i", "file:" + encoded, "-protocol_whitelist", "file"}
	args = append(args, part.args()...)
	return append(args, "-i", "file:"+input,
		"-filter_complex", graph, "-fps_mode", "passthrough", "-f", "null", "-")
}

// escapeFilter quotes a value for ffmpeg, which reads it twice: as part of the
// filter graph and as an option of one filter.
func escapeFilter(s string) string {
	s = strings.NewReplacer(`\`, `\\`, `'`, `\'`, `:`, `\:`).Replace(s)
	return strings.NewReplacer(`\`, `\\`, `'`, `\'`, `[`, `\[`, `]`, `\]`, `,`, `\,`, `;`, `\;`).Replace(s)
}

// Describe names a stream for people.
func Describe(s media.Stream) string {
	d := fmt.Sprintf("#%d %s %s", s.Index, s.Type, s.Codec)
	switch s.Type {
	case "video":
		d += fmt.Sprintf(" %dx%d", s.Width, s.Height)
	case "audio":
		d += fmt.Sprintf(" %s %dch", s.Language(), s.Channels)
	case "subtitle":
		d += " " + s.Language()
	}
	return d
}
