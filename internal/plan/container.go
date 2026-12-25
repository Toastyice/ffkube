package plan

import (
	"regexp"
	"slices"

	"github.com/Toastyice/ffkube/api/v1alpha1"
	"github.com/Toastyice/ffkube/internal/media"
)

// container describes a file format for results: its names and what it can
// store.
type container struct {
	name      string // for people
	extension string // with a dot
	muxer     string // for ffmpeg
	args      []string
	videoTags map[string]string // by codec, if ffmpeg's own choice is a bad one

	audio       []string // stored as they are; nil means any
	attachments bool
	// Only languages of three letters. ffmpeg drops others without a message.
	threeLetters bool

	subtitles []string // stored as they are
	// Text formats that are converted first, and to what.
	textSubtitles          []string
	textEncoder, textCodec string
}

var containers = map[v1alpha1.Container]container{
	v1alpha1.ContainerMKV: {
		name: "MKV", extension: ".mkv", muxer: "matroska", attachments: true,
		subtitles:     []string{"subrip", "ass", "ssa", "webvtt", "hdmv_pgs_subtitle", "dvd_subtitle", "dvb_subtitle", "hdmv_text_subtitle"},
		textSubtitles: []string{"mov_text", "text"},
		textEncoder:   "srt", textCodec: "subrip",
	},
	v1alpha1.ContainerMP4: {
		name: "MP4", extension: ".mp4", muxer: "mp4",
		// The index goes to the front, so that players can start before they have
		// the whole file.
		args: []string{"-movflags", "+faststart"},
		// Apple devices do not play H.265 with ffmpeg's default, hev1.
		videoTags: map[string]string{"hevc": "hvc1"},
		// ffmpeg also writes MP2, Vorbis and PCM, but MP2 is then labelled as MP3,
		// and few players expect the others in an MP4 file.
		audio:         []string{"aac", "ac3", "eac3", "mp3", "opus", "flac", "alac", "dts"}, // but not DTS-HD, see stores
		threeLetters:  true,
		subtitles:     []string{"mov_text"},
		textSubtitles: []string{"subrip", "ass", "ssa", "webvtt", "text"},
		textEncoder:   "mov_text", textCodec: "mov_text",
	},
}

// stores reports whether an audio track can be copied. DTS-HD has the same codec
// name as DTS, and nobody has tested yet whether MP4 keeps all of it.
func (c container) stores(s media.Stream) bool {
	return c.audio == nil || slices.Contains(c.audio, s.Codec) && (s.Codec != "dts" || !Lossless(s))
}

var threeLetters = regexp.MustCompile(`^[a-z]{3}$`)
