// Package media inspects files with ffprobe.
package media

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"time"
)

// ErrUnreadable means ffprobe could not make sense of the file.
var ErrUnreadable = errors.New("not a readable media file")

type Stream struct {
	Index       int    `json:"index"`
	Type        string `json:"codec_type"`
	Codec       string `json:"codec_name"`
	Profile     string `json:"profile"`
	Width       int    `json:"width"`
	Height      int    `json:"height"`
	PixelFormat string `json:"pix_fmt"`
	Channels    int    `json:"channels"`
	// SampleFormat is what ffmpeg decodes audio to. RawBits is how many bits of it
	// carry sound, or empty if ffprobe does not say. SampleBits puts both together.
	SampleFormat string `json:"sample_fmt"`
	RawBits      string `json:"bits_per_raw_sample"`
	SampleRate   string `json:"sample_rate"`
	// ChannelLayout is empty or "unknown" if the file does not say.
	ChannelLayout string            `json:"channel_layout"`
	AvgFrameRate  string            `json:"avg_frame_rate"`
	Tags          map[string]string `json:"tags"`
	Disposition   map[string]int    `json:"disposition"`
	Transfer      string            `json:"color_transfer"`
	Primaries     string            `json:"color_primaries"`
	Matrix        string            `json:"color_space"`
	Range         string            `json:"color_range"`
	// Loudness is only there after it was measured, by the arrangement of speakers that
	// the track was mixed to; empty is its own.
	Loudness   map[string]Loudness `json:"-"`
	CodecTag   string              `json:"codec_tag_string"`
	SideData   []SideData          `json:"side_data_list"`
	FieldOrder string              `json:"field_order"`
	// PixelShape is the width of a pixel by its height, such as "16:15" on a DVD.
	PixelShape string `json:"sample_aspect_ratio"`
	// Fields is only set after CountFields.
	Fields Fields `json:"-"`
	// Picture is what FindPicture found, without black bars. Like ShownSize, it is what a
	// player shows, after turning.
	Picture Area `json:"-"`
	// SetsChange is only set after ParameterSetsChange.
	SetsChange bool `json:"-"`
	// FrameData comes from the first frames. Most files have their HDR data
	// only there.
	FrameData []SideData `json:"-"`
}

type SideData struct {
	Type     string  `json:"side_data_type"`
	Rotation float64 `json:"rotation"` // degrees, only for "Display Matrix"
	Matrix   string  `json:"displaymatrix"`

	// Only for "DOVI configuration record".
	DolbyVision

	// Only for "Mastering display metadata". Fractions, such as "34000/50000".
	RedX         string `json:"red_x"`
	RedY         string `json:"red_y"`
	GreenX       string `json:"green_x"`
	GreenY       string `json:"green_y"`
	BlueX        string `json:"blue_x"`
	BlueY        string `json:"blue_y"`
	WhiteX       string `json:"white_point_x"`
	WhiteY       string `json:"white_point_y"`
	MinLuminance string `json:"min_luminance"`
	MaxLuminance string `json:"max_luminance"`

	// Only for "Content light level metadata".
	MaxContent int `json:"max_content"`
	MaxAverage int `json:"max_average"`
}

// ShownSize is the size a player shows. Phones store portrait videos lying on
// their side, with a note to turn them. ffmpeg turns them when it encodes.
func (s Stream) ShownSize() (width, height int) {
	for _, d := range s.SideData {
		if math.Abs(math.Mod(d.Rotation, 180)) == 90 {
			return s.Height, s.Width
		}
	}
	return s.Width, s.Height
}

// Rotated reports whether a player turns the picture.
func (s Stream) Rotated() bool {
	return slices.ContainsFunc(s.SideData, func(d SideData) bool { return d.Rotation != 0 })
}

// Language returns the normalised language, or "und" if there is no tag.
func (s Stream) Language() string {
	for k, v := range s.Tags {
		if strings.EqualFold(k, "language") {
			return NormalizeLanguage(v)
		}
	}
	return "und"
}

// CoverArt reports whether a video stream is just an embedded picture.
func (s Stream) CoverArt() bool { return s.Type == "video" && s.Disposition["attached_pic"] == 1 }

type Info struct {
	Path string
	Size int64
	// Container is mkv, mp4, mov, opus, m4a, mp3 or flac, or empty for others and if it is
	// not certain.
	Container string
	Duration  time.Duration // from the file header; 0 if missing
	Streams   []Stream
	// Tags are those of the whole file, such as the artist. Ogg files have them in the
	// track instead, see TagsInTrack.
	Tags        map[string]string
	TagsInTrack bool
	Chapters    int
}

func (i *Info) OfType(t string) []Stream {
	var out []Stream
	for _, s := range i.Streams {
		if s.Type == t && !s.CoverArt() {
			out = append(out, s)
		}
	}
	return out
}

// languages maps the codes seen in practice to ISO 639-2.
var languages = map[string]string{
	"ja": "jpn", "jp": "jpn", "japanese": "jpn",
	"en": "eng", "english": "eng",
	"de": "deu", "ger": "deu", "german": "deu",
	"fr": "fra", "fre": "fra", "french": "fra",
	"zh": "zho", "chi": "zho", "chinese": "zho",
	"es": "spa", "it": "ita", "pt": "por", "ko": "kor", "ru": "rus", "pl": "pol", "ar": "ara",
	"sv": "swe", "da": "dan", "no": "nor", "nb": "nob", "fi": "fin", "hu": "hun", "tr": "tur", "uk": "ukr",
	"el": "ell", "gre": "ell", "ro": "ron", "rum": "ron", "he": "heb", "hi": "hin", "th": "tha", "vi": "vie", "id": "ind",
	"nl": "nld", "dut": "nld", "cs": "ces", "cze": "ces",
	"hr": "hrv", "sr": "srp", "pa": "pan", "fo": "fao",
	// Some languages have a second, older code.
	"alb": "sqi", "arm": "hye", "baq": "eus", "bur": "mya", "geo": "kat", "ice": "isl", "mac": "mkd",
	"mao": "mri", "may": "msa", "per": "fas", "slo": "slk", "tib": "bod", "wel": "cym",
	// Only ffmpeg uses these, for MOV files.
	"iri": "gle", "sve": "swe",
	"": "und", "unk": "und", "unknown": "und",
}

// NormalizeLanguage turns "ja", "JPN" or "ja-JP" into "jpn".
func NormalizeLanguage(l string) string {
	l = strings.ToLower(strings.TrimSpace(l))
	l, _, _ = strings.Cut(l, "-")
	if n, ok := languages[l]; ok {
		return n
	}
	return l
}

// guessedDuration is what ffprobe prints if the file does not say how long it is, as in
// AAC files without a container. The guess was 193 seconds for a file of 20.
const guessedDuration = "Estimating duration from bitrate"

// Prober runs ffprobe, and ffmpeg where ffprobe cannot look into the pictures.
type Prober struct{ FFprobe, FFmpeg string }

func (p Prober) Probe(ctx context.Context, path string) (*Info, error) {
	out, messages, err := output(ctx, p.FFprobe, "-v", "warning", "-protocol_whitelist", "file",
		"-show_format", "-show_streams", "-show_chapters", "-of", "json", "file:"+path)
	if err != nil {
		return nil, err
	}
	var raw struct {
		Streams  []Stream   `json:"streams"`
		Chapters []struct{} `json:"chapters"`
		Format   struct {
			Name     string            `json:"format_name"`
			Duration string            `json:"duration"`
			Size     string            `json:"size"`
			Tags     map[string]string `json:"tags"`
		} `json:"format"`
	}
	if err := json.Unmarshal(out, &raw); err != nil {
		return nil, fmt.Errorf("parse ffprobe output: %w", err)
	}
	info := &Info{Path: path, Streams: raw.Streams, Tags: raw.Format.Tags, TagsInTrack: raw.Format.Name == "ogg", Chapters: len(raw.Chapters)}
	info.Size, _ = strconv.ParseInt(raw.Format.Size, 10, 64)
	if !strings.Contains(messages, guessedDuration) {
		info.Duration, _ = seconds(raw.Format.Duration)
	} else if raw.Format.Name == "wav" {
		if info.Duration, err = promisedByFile(path); err != nil {
			return nil, err
		}
	}
	if info.Container, err = containerOf(path, raw.Format.Name, raw.Format.Tags["major_brand"], info.OfType("audio")); err != nil {
		return nil, err
	}
	for i, s := range info.Streams {
		if s.Type != "video" || s.CoverArt() {
			continue
		}
		if info.Streams[i].FrameData, err = p.frameData(ctx, path, s.Index); err != nil {
			return nil, err
		}
	}
	return info, nil
}

// frameData decodes the first frames of a stream and returns what is attached to
// them.
func (p Prober) frameData(ctx context.Context, path string, stream int) ([]SideData, error) {
	out, err := p.run(ctx, "-select_streams", strconv.Itoa(stream), "-read_intervals", "%+#8",
		"-show_entries", "frame=media_type:frame_side_data", "-of", "json", "file:"+path)
	if err != nil {
		return nil, err
	}
	var raw struct {
		Frames []struct {
			SideData []SideData `json:"side_data_list"`
		} `json:"frames"`
	}
	if err := json.Unmarshal(out, &raw); err != nil {
		return nil, fmt.Errorf("parse ffprobe output: %w", err)
	}
	var data []SideData
	for _, f := range raw.Frames {
		data = append(data, f.SideData...)
	}
	return data, nil
}

func (p Prober) run(ctx context.Context, args ...string) ([]byte, error) {
	out, _, err := output(ctx, p.FFprobe, append([]string{"-v", "error", "-protocol_whitelist", "file"}, args...)...)
	return out, err
}

func output(ctx context.Context, program string, args ...string) (out []byte, messages string, err error) {
	var stdout, stderr bytes.Buffer
	cmd := exec.CommandContext(ctx, program, args...)
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		return nil, "", probeError(ctx, err, stderr.String())
	}
	return stdout.Bytes(), stderr.String(), nil
}

func probeError(ctx context.Context, err error, stderr string) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if exit := new(exec.ExitError); errors.As(err, &exit) && exit.Exited() {
		return fmt.Errorf("%w: %s", ErrUnreadable, strings.TrimSpace(stderr))
	}
	return fmt.Errorf("inspect the file: %w", err)
}

// Track summarises the packets that are really in one stream.
type Track struct {
	Packets    int64
	Bytes      int64
	Start, End time.Duration

	// Shown is the start without the packets that a player reads but does not show.
	Shown  time.Duration
	Hidden int64 // number of those packets
	NoTime int64 // packets that do not say when they are shown
	// Times has when each packet of a video is shown, after the first one, in units
	// of timeUnit. A film of three hours needs 1 MB.
	Times []int32
	base  time.Duration
	timed bool // has a packet with a time, so Start and End are known
}

const timeUnit = 100 * time.Microsecond

func (t Track) Span() time.Duration { return t.End - t.Start }

type Tracks map[int]Track

// End is the latest point covered by any track.
func (t Tracks) End() time.Duration {
	var end time.Duration
	for _, tr := range t {
		end = max(end, tr.End)
	}
	return end
}

// ScanPackets reads the whole file. Headers can claim a duration that the
// file does not contain, for example after an interrupted download; the
// packets cannot.
func (p Prober) ScanPackets(ctx context.Context, path string) (Tracks, error) {
	var stderr bytes.Buffer
	cmd := exec.CommandContext(ctx, p.FFprobe, "-v", "error", "-protocol_whitelist", "file",
		"-show_entries", "packet=codec_type,stream_index,pts_time,dts_time,duration_time,size,flags",
		"-of", "compact=p=0", "file:"+path)
	cmd.Stderr = &stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("run ffprobe: %w", err)
	}
	tracks := Tracks{}
	sc := bufio.NewScanner(stdout)
	sc.Buffer(nil, 1<<20)
	for sc.Scan() {
		tracks.add(sc.Text())
	}
	scanErr := sc.Err()
	if scanErr != nil {
		_ = cmd.Process.Kill()
	}
	if err := cmd.Wait(); err != nil && scanErr == nil {
		return nil, probeError(ctx, err, stderr.String())
	}
	return tracks, scanErr
}

func (t Tracks) add(line string) {
	index := -1
	var size int64
	var pts, dts, dur time.Duration
	var hasPTS, hasDTS, video, hidden bool
	for field := range strings.SplitSeq(line, "|") {
		k, v, _ := strings.Cut(field, "=")
		switch k {
		case "stream_index":
			if n, err := strconv.Atoi(v); err == nil {
				index = n
			}
		case "pts_time":
			pts, hasPTS = seconds(v)
		case "dts_time":
			dts, hasDTS = seconds(v)
		case "duration_time":
			dur, _ = seconds(v)
		case "size":
			size, _ = strconv.ParseInt(v, 10, 64)
		case "codec_type":
			video = v == "video"
		case "flags":
			hidden = strings.Contains(v, "D")
		}
	}
	if index < 0 {
		return
	}
	tr := t[index]
	tr.Packets++
	tr.Bytes += size
	tr.addTime(pts, hasPTS, video, hidden)
	if !hasPTS {
		pts, hasPTS = dts, hasDTS
	}
	if hasPTS {
		if !tr.timed || pts < tr.Start {
			tr.Start = pts
		}
		if !tr.timed || pts+dur > tr.End {
			tr.End = pts + dur
		}
		tr.timed = true
	}
	t[index] = tr
}

func seconds(s string) (time.Duration, bool) {
	f, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return 0, false
	}
	return time.Duration(f * float64(time.Second)), true
}
