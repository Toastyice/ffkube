package plan

import (
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"maps"
	"path"
	"slices"
	"strconv"
	"strings"

	"github.com/Toastyice/ffkube/api/v1alpha1"
	"github.com/Toastyice/ffkube/internal/media"
)

// buildAudio plans a file without a video: music, a podcast or an audiobook.
func buildAudio(info *media.Info, spec *v1alpha1.TranscodeProfileSpec) (*Plan, error) {
	format, ok := containers[spec.Container]
	if !ok {
		return nil, fmt.Errorf("%w: unknown container %q", ErrUnsupported, spec.Container)
	}
	if videos := info.OfType("video"); len(videos) > 0 {
		return nil, fmt.Errorf("%w: the file has a video (%s), and %s stores only audio", ErrUnsupported, Describe(videos[0]), format.name)
	}
	audio := info.OfType("audio")
	if len(audio) == 0 {
		return nil, fmt.Errorf("%w: the file has no audio", ErrUnsupported)
	}
	if why := skipReason(info, media.Stream{}, spec); why != "" {
		return &Plan{Move: true, Reason: why, AudioOnly: true}, nil
	}
	p := &Plan{AudioOnly: true, container: format, tagsInTrack: info.TagsInTrack}
	if err := p.addAudio(audio, spec.Audio); err != nil {
		return nil, err
	}
	if len(p.Outputs) != 1 {
		return nil, fmt.Errorf("%w: the file has %d audio tracks, and ffkube puts only one into %s; choose it with audio.keepLanguages",
			ErrUnsupported, len(p.Outputs), format.name)
	}
	ext := strings.ToLower(path.Ext(info.Path))
	if p.Audio().Copied() && info.Container == string(spec.Container) && (ext == format.extension || slices.Contains(format.aliases, ext)) {
		// A new file could only lose something, such as tags that ffkube does not know.
		return &Plan{Move: true, Reason: "already " + format.name + ", and the profile changes nothing", AudioOnly: true}, nil
	}
	p.addCovers(info)
	for _, s := range info.Streams {
		if s.Type != "video" && s.Type != "audio" {
			p.drop(s, "not audio")
		}
	}
	if info.Chapters > 0 && format.noChapters {
		p.Warning = append(p.Warning, fmt.Sprintf("the %d chapters are lost, because %s cannot store them", info.Chapters, format.name))
	}
	p.setLanguages()
	p.planTags(info)
	return p, nil
}

// Audio is the only track of a plan with AudioOnly.
func (p *Plan) Audio() Output { return p.Outputs[0] }

// CopiesVideo reports whether the result has the video of the source.
func (p *Plan) CopiesVideo() bool { return !p.AudioOnly && p.Video().Copied() }

// Cover reports whether an output is a picture that belongs to the music.
func (o Output) Cover() bool { return o.Source.CoverArt() }

func (p *Plan) addCovers(info *media.Info) {
	for _, s := range info.Streams {
		if !s.CoverArt() {
			continue
		}
		why := ""
		switch {
		case s.Codec != "mjpeg" && s.Codec != "png":
			why = "only JPEG and PNG pictures are kept"
		case s.Width <= 0 || s.Height <= 0:
			why = "the picture is damaged"
		case p.container.pictureTag && len(p.Outputs) > 1:
			// ffmpeg cannot write the same tag twice.
			why = "only one picture is kept in " + p.container.name
		}
		if why != "" {
			p.drop(s, why)
			p.Warning = append(p.Warning, fmt.Sprintf("the picture %s was removed: %s", Describe(s), why))
			continue
		}
		p.Outputs = append(p.Outputs, copyOf(s, "cover picture"))
	}
}

// technicalTags describe the old file. ffmpeg writes its own, or they would be wrong in the
// new one. ITUNSMPB is the length of the silence that the old encoder added.
var technicalTags = []string{"ENCODER", "LANGUAGE", "MAJOR_BRAND", "MINOR_VERSION", "COMPATIBLE_BRANDS", "HANDLER_NAME", "VENDOR_ID",
	"DURATION", "TLEN", "ITUNSMPB", "CREATION_TIME"}

// fileTags returns the names of the tags that belong to the whole file.
func fileTags(info *media.Info) []string {
	all := maps.Clone(info.Tags)
	if audio := info.OfType("audio"); info.TagsInTrack && len(audio) > 0 {
		all = audio[0].Tags
	}
	return slices.Sorted(maps.Keys(all))
}

func (p *Plan) planTags(info *media.Info) {
	stale := staleTags(p.Audio().Source)
	for _, name := range fileTags(info) {
		switch upper := strings.ToUpper(name); {
		case slices.Contains(technicalTags, upper) || slices.Contains(stale, name) || p.Audio().leveled && loudnessTag(name):
			if upper != "ENCODER" { // else ffmpeg would not write its own name
				p.clearTags = append(p.clearTags, name)
			}
		default:
			p.tags = append(p.tags, name)
		}
	}
}

// LostTags returns the names of the tags that the result does not have. M4A knows only a
// fixed list, and ffmpeg leaves out all others without a message.
func (p *Plan) LostTags(result *media.Info) []string {
	have := fileTags(result)
	return slices.DeleteFunc(slices.Clone(p.tags), func(name string) bool {
		return slices.ContainsFunc(have, func(h string) bool { return strings.EqualFold(h, name) })
	})
}

// PictureTag returns the picture that must be written as a tag, if there is one.
func (p *Plan) PictureTag() (media.Stream, bool) {
	if !p.AudioOnly || !p.container.pictureTag || len(p.Outputs) < 2 {
		return media.Stream{}, false
	}
	return p.Outputs[1].Source, true
}

// PictureArgs writes a picture to a file of its own.
func PictureArgs(input string, s media.Stream, file string) []string {
	return []string{"-hide_banner", "-nostdin", "-y", "-v", "warning", "-protocol_whitelist", "file", "-i", "file:" + input,
		"-map", "0:" + strconv.Itoa(s.Index), "-c", "copy", "-f", "image2pipe", "file:" + file}
}

// PictureTagFile returns a file for WithTagFile. Ogg stores a picture as text, in the form
// that FLAC has for it: https://www.rfc-editor.org/rfc/rfc9639#section-8.8. ffmpeg reads that,
// but does not write it by itself.
func PictureTagFile(s media.Stream, picture []byte) []byte {
	number := func(b []byte, n int) []byte { return binary.BigEndian.AppendUint32(b, uint32(n)) } //nolint:gosec // never negative
	mime := map[string]string{"mjpeg": "image/jpeg", "png": "image/png"}[s.Codec]
	block := number(nil, max(slices.Index(pictureKinds, pictureKind(s)), 0))
	block = append(number(block, len(mime)), mime...)
	block = number(block, 0) // no description
	block = number(number(block, s.Width), s.Height)
	block = number(number(block, 24), 0) // bits of a pixel, and no list of colours
	block = append(number(block, len(picture)), picture...)
	text := strings.ReplaceAll(base64.StdEncoding.EncodeToString(block), "=", `\=`)
	return []byte(";FFMETADATA1\n[STREAM]\nMETADATA_BLOCK_PICTURE=" + text + "\n")
}

// pictureKinds are numbered from 0. ffmpeg has the kind in the comment of the picture.
var pictureKinds = []string{"Other", "32x32 pixels 'file icon'", "Other file icon", "Cover (front)", "Cover (back)", "Leaflet page",
	"Media (e.g. label side of CD)", "Lead artist/lead performer/soloist", "Artist/performer", "Conductor", "Band/Orchestra", "Composer",
	"Lyricist/text writer", "Recording Location", "During recording", "During performance", "Movie/video screen capture",
	"A bright coloured fish", "Illustration", "Band/artist logotype", "Publisher/Studio logotype"}

// pictureKind is the front cover if the file does not say, as in M4A.
func pictureKind(s media.Stream) string {
	for k, v := range s.Tags {
		if strings.EqualFold(k, "comment") && slices.Contains(pictureKinds, v) {
			return v
		}
	}
	return "Cover (front)"
}

// WithTagFile returns the same plan with more tags for the track, see PictureTagFile.
func (p *Plan) WithTagFile(file string) *Plan {
	c := *p
	c.tagFile = file
	return &c
}

func (p *Plan) audioArgs(args []string, output string) []string {
	o := p.Audio()
	if p.tagFile != "" {
		args = append(args, "-protocol_whitelist", "file", "-f", "ffmetadata", "-i", "file:"+p.tagFile)
	}
	track := strconv.Itoa(o.Source.Index)
	args = append(args, "-map", "0:"+track)
	covers := p.Outputs[1:]
	if p.container.pictureTag {
		covers = nil
	}
	for _, c := range covers {
		args = append(args, "-map", "0:"+strconv.Itoa(c.Source.Index))
	}
	args = append(args, "-map_chapters", "0", "-map_metadata", "0")
	if p.tagsInTrack {
		args = append(args, "-map_metadata", "0:s:"+track)
	}
	// Tags of the track, such as HandlerName, would end up between those of the music.
	if p.tagFile != "" {
		args = append(args, "-map_metadata:s:0", "1:s:0")
	} else {
		args = append(args, "-map_metadata:s:0", "-1")
	}
	for _, name := range p.clearTags {
		args = append(args, "-metadata", name+"=")
	}
	args = append(args, "-c:0", o.Encoder)
	for _, a := range o.Args {
		args = append(args, strings.ReplaceAll(a, "{n}", "0"))
	}
	if code, _ := (p.container.languageCode(o.Language)); code != "und" {
		args = append(args, "-metadata:s:0", "language="+code)
	}
	for i, c := range covers {
		n := strconv.Itoa(i + 1)
		args = append(args, "-c:"+n, "copy", "-disposition:"+n, "attached_pic", "-metadata:s:"+n, "comment="+pictureKind(c.Source))
	}
	args = append(args, p.container.args...)
	return append(args, "-f", p.container.muxer, "file:"+output)
}
