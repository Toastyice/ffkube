package plan

import (
	"fmt"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/Toastyice/ffkube/api/v1alpha1"
	"github.com/Toastyice/ffkube/internal/media"
)

type proresProfile struct {
	number int // for ffmpeg
	// The most bits that the encoder spends on a block of 16x16 pixels, for pictures of
	// up to 1620, 2700 and 6075 blocks, and for larger ones (prores_profile_info in
	// ffmpeg's proresenc_kostya_common.c).
	bits [4]int
}

var proresProfiles = map[v1alpha1.ProResProfile]proresProfile{
	v1alpha1.ProResProxy:    {0, [4]int{300, 242, 220, 194}},
	v1alpha1.ProResLT:       {1, [4]int{720, 560, 490, 440}},
	v1alpha1.ProResStandard: {2, [4]int{1050, 808, 710, 632}},
	v1alpha1.ProResHQ:       {3, [4]int{1566, 1216, 1070, 950}},
}

var (
	// Pictures without any colour channel are not among them: in a test, ffmpeg changed
	// the brightness of some.
	proresSource = regexp.MustCompile(`^(yuvj?4(20|22|44|40|11|10)p([0-9]+[lb]e)?|yuyv422|uyvy422)$`)
	rgbPixels    = regexp.MustCompile(`rgb|bgr|gbr`)
	alphaPixels  = regexp.MustCompile(`^(yuva|gbrap|ya[0-9]|ayuv|vuya|pal8)|rgba|bgra|argb|abgr`)
	// ffmpeg stops with an error for videos with another colour matrix.
	proresMatrix = []string{"", "unknown", "bt709", "fcc", "bt470bg", "smpte170m", "smpte240m", "bt2020nc"}
)

// prores always uses prores_ks. In tests the other encoder of ffmpeg, prores_aw, was
// faster and at least as good, but nothing limits the size of its results: for
// difficult pictures they were four times as large.
func prores(spec *v1alpha1.VideoSpec, s media.Stream, threads int) (encoding, error) {
	refuse := func(format string, args ...any) (encoding, error) {
		return encoding{}, fmt.Errorf("%w: video.prores cannot convert this video: %s", ErrUnsupported, fmt.Sprintf(format, args...))
	}
	profile, ok := proresProfiles[spec.ProRes.Profile]
	switch {
	case !ok:
		return refuse("unknown profile %q", spec.ProRes.Profile)
	case alphaPixels.MatchString(s.PixelFormat):
		return refuse("it can have transparent parts (%s), which would be lost", s.PixelFormat)
	case rgbPixels.MatchString(s.PixelFormat) || s.Matrix == "gbr":
		return refuse("its pixels are stored as RGB (%s), and the colours could change", s.PixelFormat)
	case s.PixelFormat == "":
		return refuse("its pixel format is unknown")
	case !proresSource.MatchString(s.PixelFormat):
		return refuse("its pixel format %s is not supported", s.PixelFormat)
	case !slices.Contains(proresMatrix, s.Matrix):
		return refuse("its colour matrix %s is not supported", s.Matrix)
	case s.LabelledInterlaced() && !ChecksPictures(spec):
		// ProRes has twice as many lines of colour as most sources. Making them from
		// lines of two different moments ruins the colours of everything that moves.
		return refuse("it is marked as interlaced; set video.interlaced to Deinterlace")
	}
	return encoding{
		encoder: "prores_ks", codec: "prores", pixelFormat: "yuv422p10le",
		args: []string{
			"-profile:{n}", strconv.Itoa(profile.number),
			// The name of Apple's encoder. ffmpeg writes its own otherwise, and it is not
			// known whether every program for editing accepts that.
			"-vendor", "apl0",
			// ffmpeg also turns the full colour range into the usual one here, the only
			// one that ProRes knows.
			"-pix_fmt", "yuv422p10le",
			"-threads:{n}", strconv.Itoa(max(threads, 1)),
		},
		reason: "ProRes " + string(spec.ProRes.Profile),
	}, nil
}

// ProResSize returns limits for the size of the result in bytes. It cannot be smaller
// than least: that is what black pictures need, and the audio that has a known size.
// most is for pictures full of noise, and a real video needs less.
func (p *Plan) ProResSize(profile v1alpha1.ProResProfile, tracks media.Tracks) (least, most int64) {
	columns, rows := (p.Width+15)/16, (p.Height+15)/16
	blocks := columns * rows
	size := 0
	for size < 3 && blocks > []int{1620, 2700, 6075}[size] {
		size++
	}
	frames := float64(p.Frames(tracks[p.Video().Source.Index].Packets))
	// The encoder writes slices of up to 8 blocks. Each has 8 bytes of headers, and at
	// least 1 bit for each of the 64 small squares of colour or brightness in it.
	low := frames * float64(rows*(columns/8)) * (8 + 64/8)
	// Slices at the right edge have fewer blocks, so there are up to 3 more in a row.
	high := frames * float64(blocks*proresProfiles[profile].bits[size]/8+rows*(columns/8+3)*8+400)
	for _, o := range p.Outputs[1:] {
		track := tracks[o.Source.Index]
		switch {
		case o.Copied():
			low += float64(track.Bytes)
			high += float64(track.Bytes)
		case o.Source.Type == "audio" && strings.HasPrefix(o.Codec, "pcm_"):
			bits, _ := strconv.Atoi(digits.FindString(o.Codec))
			low += soundBytes(o, bits, track)
			high += soundBytes(o, bits, track)
		case o.Source.Type == "audio":
			high += soundBytes(o, 24, track) // compressed, so it is less
		}
	}
	// A little less and more, for the index and rounded times.
	return int64(math.Floor(low * 0.98)), int64(math.Ceil(high*1.02)) + 1<<20
}

var digits = regexp.MustCompile(`[0-9]+`)

// soundBytes is the size of uncompressed audio, or 0 if the file does not say enough.
func soundBytes(o Output, bits int, track media.Track) float64 {
	rate, _ := strconv.Atoi(o.Source.SampleRate)
	return float64(rate*o.Channels*bits/8) * track.Span().Seconds()
}

// HeaderTracks guesses from the start of a file what ScanPackets would find, except
// for the size of the tracks.
func HeaderTracks(info *media.Info) media.Tracks {
	tracks := media.Tracks{}
	for _, s := range info.Streams {
		tracks[s.Index] = media.Track{Packets: int64(info.Duration.Seconds() * frameRate(s)), End: info.Duration}
	}
	return tracks
}
