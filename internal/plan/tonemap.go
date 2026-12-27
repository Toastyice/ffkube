package plan

import (
	"fmt"
	"slices"
	"strings"

	"github.com/Toastyice/ffkube/api/v1alpha1"
	"github.com/Toastyice/ffkube/internal/media"
)

const (
	// White paper and faces are made for this brightness in HDR videos, in nits (ITU-R BT.2408).
	hdrWhite = 203
	// The usual brightest point of HDR10 films, and by definition the one of HLG.
	usualPeak = 1000
)

// toneMaps reports whether the profile turns this video into a normal one.
func toneMaps(s media.Stream, spec *v1alpha1.VideoSpec) bool {
	return spec.HDR == v1alpha1.HDRToneMap && s.HDR() != ""
}

// checkToneMap refuses videos whose colours ffkube would have to guess.
func checkToneMap(s media.Stream) error {
	refuse := func(why string) error {
		return fmt.Errorf("%w: hdr: ToneMap cannot convert this video: %s", ErrUnsupported, why)
	}
	switch {
	case s.HDR() == "Dolby Vision":
		return refuse("it is Dolby Vision, which can store its colours in a form of its own")
	case s.Transfer != "smpte2084" && s.Transfer != "arib-std-b67":
		return refuse(fmt.Sprintf("it is %s, but its brightness curve is %q", s.HDR(), s.Transfer))
	case !slices.Contains([]string{"bt2020", "smpte432", "smpte431"}, stated(s.Primaries, "bt2020")):
		return refuse("its colour primaries " + s.Primaries + " are not supported")
	case stated(s.Matrix, "bt2020nc") != "bt2020nc" || rgbPixels.MatchString(s.PixelFormat):
		return refuse(fmt.Sprintf("its colour matrix %q with the pixel format %s is not supported", s.Matrix, s.PixelFormat))
	}
	return nil
}

// toneMapFilter turns HDR into the colours of normal videos, BT.709. Dark and middle tones
// keep their brightness, and only the highlights are pressed together: the curve mobius
// does that, while the more common hable makes the whole picture darker.
func toneMapFilter(s media.Stream, pixelFormat string) string {
	limits := "tv"
	if s.Range == "pc" || strings.HasPrefix(s.PixelFormat, "yuvj") {
		limits = "pc"
	}
	dither := ""
	if pixelFormat == "yuv420p" {
		dither = ":dither=ordered" // against stripes in skies
	}
	return strings.Join([]string{
		// zscale stops with an error if a file does not name all of these.
		fmt.Sprintf("setparams=color_primaries=%s:color_trc=%s:colorspace=bt2020nc:range=%s", stated(s.Primaries, "bt2020"), s.Transfer, limits),
		fmt.Sprintf("zscale=transfer=linear:npl=%d:primaries=bt709:matrix=gbr", hdrWhite),
		"format=gbrpf32le",
		fmt.Sprintf("tonemap=mobius:desat=0:peak=%.3f", float64(peak(s))/hdrWhite),
		"zscale=transfer=bt709:primaries=bt709:matrix=bt709:range=tv:chromal=left" + dither,
		"format=" + pixelFormat,
		// Otherwise the result still says how bright the HDR video was, and a TV may believe it.
		// zscale drops only what single frames say, such as HDR10+.
		"sidedata=delete:type=MASTERING_DISPLAY_METADATA",
		"sidedata=delete:type=CONTENT_LIGHT_LEVEL",
		"sidedata=delete:type=AMBIENT_VIEWING_ENVIRONMENT",
	}, ",")
}

// peak returns the brightness in nits that becomes the white of the result.
func peak(s media.Stream) int {
	if s.Transfer == "arib-std-b67" {
		return usualPeak
	}
	brightest, _ := s.LightLevel()
	if display := s.MasteringDisplay(); brightest == 0 && display != nil {
		brightest = int(display[9])
	}
	if brightest <= 0 || brightest > 10000 { // more than HDR10 can store
		return usualPeak
	}
	return max(brightest, hdrWhite) // a dark film stays dark
}

// stated returns the usual value for a video that does not name one.
func stated(value, usual string) string {
	if slices.Contains([]string{"", "unknown", "reserved"}, value) {
		return usual
	}
	return value
}
