package plan

import (
	"fmt"
	"path"
	"slices"
	"strconv"
	"strings"

	"github.com/Toastyice/ffkube/api/v1alpha1"
	"github.com/Toastyice/ffkube/internal/media"
)

// copyable lists the containers that a video can be copied into, by ffmpeg's names.
// Each pair was tried: ffmpeg also writes some files that nothing can read, or that
// few players expect, and still reports success.
var copyable = map[string][]string{
	"h264":       {"matroska", "mp4", "mov"},
	"hevc":       {"matroska", "mp4", "mov"},
	"mpeg2video": {"matroska", "mp4", "mov"},
	"mpeg4":      {"matroska", "mp4", "mov"},
	"av1":        {"matroska", "mp4"},
	"vp9":        {"matroska", "mp4"},
	"prores":     {"matroska", "mov"},
	"dnxhd":      {"matroska", "mov"},
	"mjpeg":      {"matroska", "mov"},
	"vp8":        {"matroska"},
	"ffv1":       {"matroska"},
	"theora":     {"matroska"},
	"vc1":        {"matroska"},
	"wmv1":       {"matroska"},
	"wmv2":       {"matroska"},
	"msmpeg4v3":  {"matroska"},
	"flv1":       {"matroska"},
}

// copyVideo keeps the video as it is, if the container can store it with everything
// that belongs to it.
func copyVideo(s media.Stream, to container) (encoding, error) {
	mkv := to.muxer == "matroska"
	refuse := func(what string) (encoding, error) {
		hint := ""
		if !mkv && slices.Contains(copyable[s.Codec], "matroska") {
			hint = "; use container: mkv"
		}
		return encoding{}, fmt.Errorf("%w: %s cannot store %s without a new encoding%s", ErrUnsupported, to.name, what, hint)
	}
	if !slices.Contains(copyable[s.Codec], to.muxer) {
		return refuse(s.Codec + " videos")
	}
	enc := encoding{encoder: "copy", codec: s.Codec, reason: "copied unchanged", unchanged: true,
		// Without this, ffmpeg leaves out everything before the first full picture. A
		// recording that starts in the middle of a scene would lose its first second.
		args: []string{"-copyinkf:{n}"}}

	switch hdr := s.HDR(); hdr {
	case "", media.HDR10, "HLG":
	case "HDR10+":
		if s.Codec != "hevc" && (s.Codec != "vp9" || !mkv) { // VP9 has it only in the container
			return refuse(s.Codec + " videos with HDR10+")
		}
	case "Dolby Vision":
		dv := s.DolbyVision()
		switch {
		case s.Codec != "hevc":
			return refuse(s.Codec + " videos with Dolby Vision")
		case mkv && (dv == nil || slices.Contains([]int{5, 7, 8}, dv.Profile)):
		case to.muxer == "mp4" && dv != nil && dv.Profile == 8:
			enc.outputArgs = []string{"-strict", "unofficial"} // else ffmpeg drops the description
		case dv == nil:
			return refuse("Dolby Vision videos without a description in the header")
		default:
			return refuse(fmt.Sprintf("videos with Dolby Vision profile %d", dv.Profile))
		}
	default:
		return refuse("videos with " + hdr)
	}
	switch {
	case !mkv && s.Transparent():
		return refuse("transparent videos")
	case !mkv && (s.Has("Stereo 3D") || s.Has("Spherical Mapping")):
		return refuse("3D and 360 degree videos")
	case s.SetsChange && to.videoTags[s.Codec] == "hvc1":
		return refuse("H.265 videos that change their settings on the way")
	}
	if mkv && (s.CodecTag == "dvh1" || s.CodecTag == "dvhe") {
		// Matroska has no such names. ffmpeg stops at the one from the source.
		enc.args = append(enc.args, "-tag:{n}", "hvc1")
	}
	return enc, nil
}

// CopyProblem says why KeepVideo would lose something, or returns nil.
func (p *Plan) CopyProblem() error {
	_, err := copyVideo(p.Video().Source, p.container)
	return err
}

// NeedsParameterSets reports whether Build must know if the parameter sets of the
// video change. Finding out means reading the whole file.
func NeedsParameterSets(info *media.Info, video media.Stream, spec *v1alpha1.TranscodeProfileSpec) bool {
	return spec.Video.Copy != nil && containers[spec.Container].videoTags[video.Codec] == "hvc1" && !nothingToDo(info, video, spec)
}

// nothingToDo reports whether a file already is what the profile asks for. Then it is
// better to leave it alone: a new file would lose what ffkube does not know, such as
// cover pictures.
func nothingToDo(info *media.Info, video media.Stream, spec *v1alpha1.TranscodeProfileSpec) bool {
	format := containers[spec.Container]
	if info.Container != string(spec.Container) || !strings.EqualFold(path.Ext(info.Path), format.extension) {
		return false
	}
	if format.videoTags[video.Codec] == "hvc1" && video.CodecTag != "hvc1" && video.CodecTag != "dvh1" {
		return false // Apple devices would not play it
	}
	if spec.Attachments == v1alpha1.AttachmentsRemove && len(info.OfType("attachment")) > 0 {
		return false
	}
	audio, subtitles := info.OfType("audio"), info.OfType("subtitle")
	p := &Plan{container: format}
	if p.addAudio(audio, spec.Audio) != nil || p.addSubtitles(subtitles, spec.Subtitles) != nil {
		return false
	}
	changes := func(o Output) bool { return !o.Copied() || o.Default != nil && *o.Default != isDefault(o.Source) }
	return len(p.Outputs) == len(audio)+len(subtitles) && !slices.ContainsFunc(p.Outputs, changes)
}

// packetFilters bring a video into one form. Formats store the same H.264 and H.265
// pictures with different marks between them, which this filter writes anew, and the
// parameter sets, which it removes, at different places.
var packetFilters = map[string]string{
	"h264": "filter_units=remove_types=7-9",
	"hevc": "filter_units=remove_types=32-35",
}

// HashArgs makes ffmpeg write a checksum of all packets of a video to a file. They
// describe one output, and follow the input and other outputs.
func HashArgs(s media.Stream, file string) []string {
	args := []string{"-map", "0:" + strconv.Itoa(s.Index), "-c", "copy", "-copyinkf"}
	if f := packetFilters[s.Codec]; f != "" {
		args = append(args, "-bsf:v", f)
	}
	return append(args, "-f", "streamhash", "-hash", "md5", "file:"+file)
}
