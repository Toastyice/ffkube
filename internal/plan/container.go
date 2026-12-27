package plan

import (
	"regexp"
	"slices"
	"strings"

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
	noAudio     []string // exceptions from any
	attachments bool
	// For files without a video. They have one audio track, and the covers in it.
	audioOnly  bool
	aliases    []string // other extensions for the same thing
	pictureTag bool     // the cover is a tag, see PictureTag
	noChapters bool
	// language returns the code to write, and whether the format can store the
	// language at all. ffmpeg drops others without a message. nil means any.
	language func(string) (code string, ok bool)

	subtitles []string // stored as they are
	// Text formats that are converted first, and to what.
	textSubtitles          []string
	textEncoder, textCodec string
}

var containers = map[v1alpha1.Container]container{
	v1alpha1.ContainerMKV: {
		name: "MKV", extension: ".mkv", muxer: "matroska", attachments: true,
		// ffmpeg stops with an error for these.
		noAudio:       []string{"pcm_s8", "pcm_f32be", "pcm_f64be", "pcm_bluray", "pcm_dvd"},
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
		language:      mp4Language,
		subtitles:     []string{"mov_text"},
		textSubtitles: []string{"subrip", "ass", "ssa", "webvtt", "text"},
		textEncoder:   "mov_text", textCodec: "mov_text",
	},
	v1alpha1.ContainerMOV: {
		name: "MOV", extension: ".mov", muxer: "mov",
		args:      []string{"-movflags", "+faststart"},
		videoTags: map[string]string{"hevc": "hvc1"},
		// ffmpeg refuses FLAC, Opus and TrueHD. It writes WMA without a message, but
		// nothing can read it. DTS, MP2 and Vorbis are unusual in this format.
		audio: []string{"pcm_s16le", "pcm_s16be", "pcm_s24le", "pcm_s24be", "pcm_s32le", "pcm_s32be",
			"pcm_f32le", "pcm_f32be", "pcm_f64le", "pcm_f64be", "pcm_u8", "pcm_s8", "aac", "ac3", "eac3", "mp3", "alac"},
		language:      movLanguage,
		subtitles:     []string{"mov_text"},
		textSubtitles: []string{"subrip", "ass", "ssa", "webvtt", "text"},
		textEncoder:   "mov_text", textCodec: "mov_text",
	},
	v1alpha1.ContainerOpus: {
		name: "Opus", extension: ".opus", muxer: "opus", audioOnly: true, pictureTag: true, audio: []string{"opus"},
	},
	v1alpha1.ContainerM4A: {
		// Not the muxer mp4: some players look at the brand that only this one writes.
		name: "M4A", extension: ".m4a", aliases: []string{".m4b"}, muxer: "ipod", audioOnly: true,
		args:     []string{"-movflags", "+faststart"},
		audio:    []string{"aac", "alac"},
		language: mp4Language,
	},
	v1alpha1.ContainerMP3: {
		name: "MP3", extension: ".mp3", muxer: "mp3", audioOnly: true,
		args:     []string{"-id3v2_version", "3"}, // many old devices do not know version 4
		audio:    []string{"mp3"},
		language: noTrackLanguage,
	},
	v1alpha1.ContainerFLAC: {
		name: "FLAC", extension: ".flac", muxer: "flac", audioOnly: true, noChapters: true,
		audio:    []string{"flac"},
		language: noTrackLanguage,
	},
}

// stores reports whether an audio track can be copied. DTS-HD has the same codec
// name as DTS, and nobody has tested yet whether MP4 keeps all of it.
func (c container) stores(s media.Stream) bool {
	if slices.Contains(c.noAudio, s.Codec) {
		return false
	}
	return c.audio == nil || slices.Contains(c.audio, s.Codec) && (s.Codec != "dts" || !Lossless(s))
}

func (c container) languageCode(l string) (code string, ok bool) {
	if c.language == nil {
		return l, true
	}
	return c.language(l)
}

var threeLetters = regexp.MustCompile(`^[a-z]{3}$`)

// noTrackLanguage is for formats where only the whole file can have a language. ffmpeg copies
// that with the other tags.
func noTrackLanguage(l string) (string, bool) { return l, l == "und" }

func mp4Language(l string) (string, bool) { return l, threeLetters.MatchString(l) }

// movLanguages are the languages that MOV can store. It has a fixed list from the
// time before the codes of ISO 639-2 (mov_mdhd_language_map in ffmpeg's isom.c), so
// ffmpeg writes a few only under an old or shortened code. The spaces belong to it.
// media.NormalizeLanguage must know every code on the right.
var movLanguages = map[string]string{
	"bod": "tib", "cym": "wel", "deu": "ger", "ell": "gre", "eus": "baq", "fao": "fo ", "fas": "per", "gle": "iri",
	"hrv": "hr ", "hye": "arm", "isl": "ice", "kat": "geo", "mkd": "mac", "msa": "may", "mya": "bur", "nld": "dut",
	"pan": "pa ", "sqi": "alb", "srp": "sr ", "swe": "sve", "zho": "chi",
}

// movSameLanguages are written as they are.
const movSameLanguages = "amh ara asm aym aze bel ben bul cat ces dan dzo eng epo est fin fra grn guj heb hin hun ind ita jav jpn " +
	"kan kas kaz khm kin kir kor kur lao lat lav lit mal mar mlg mlt mol mon nep nor nya ori orm pol por pus que ron run rus " +
	"san sin slk slv smi snd som spa swa tam tat tel tgk tgl tha tir tuk tur uig ukr und urd uzb vie yid"

func movLanguage(l string) (string, bool) {
	if code, ok := movLanguages[l]; ok {
		return code, true
	}
	return l, slices.Contains(strings.Fields(movSameLanguages), l)
}
