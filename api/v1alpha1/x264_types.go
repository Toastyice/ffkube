package v1alpha1

// X264Spec has the options of x264, an encoder for H.264. Those that are not
// set are decided by preset and tune. Names and ranges are explained in the
// output of "x264 --fullhelp".
//
// ffmpeg only prints a message about an option it does not know, and x264
// silently ignores some that do not fit the preset or tune. So the rules here
// refuse what would have no effect.
// +kubebuilder:validation:XValidation:rule="self.crf[size(self.crf)-1].minWidth == 0",message="the last crf rule must have minWidth 0, so that every file matches"
// +kubebuilder:validation:XValidation:rule="self.crf.map(r, -r.minWidth).isSorted() && self.crf.all(a, self.crf.exists_one(b, b.minWidth == a.minWidth))",message="order crf rules from widest to narrowest, or some can never match"
// +kubebuilder:validation:XValidation:rule="self.crf.all(r, r.value >= 1 && r.value <= 51)",message="crf values must be 1 to 51"
// +kubebuilder:validation:XValidation:rule="!has(self.aqStrength) || !has(self.aqMode) || self.aqMode != 'Disabled'",message="aqStrength has no effect with aqMode Disabled"
// +kubebuilder:validation:XValidation:rule="!has(self.aqStrength) || !has(self.aqMode) || self.aqMode == 'Disabled' || double(self.aqStrength) > 0.0",message="aqStrength 0 turns aqMode off; use aqMode Disabled instead"
// +kubebuilder:validation:XValidation:rule="!has(self.aqStrength) || has(self.aqMode) || !(self.preset == 'ultrafast' || (has(self.tune) && self.tune == 'psnr'))",message="aqStrength also needs aqMode here, because this preset or tune turns it off"
// +kubebuilder:validation:XValidation:rule="!has(self.psyRd) || !(self.preset in ['ultrafast', 'superfast', 'veryfast', 'faster'])",message="psyRd has no effect with presets faster than fast"
// +kubebuilder:validation:XValidation:rule="!has(self.psyRd) || !has(self.tune) || !(self.tune in ['psnr', 'ssim'])",message="psyRd has no effect with tune psnr or ssim"
// +kubebuilder:validation:XValidation:rule="!has(self.bframes) || self.bframes == 0 || !has(self.profile) || self.profile != 'baseline'",message="profile baseline does not allow bframes"
type X264Spec struct {
	// Preset is how much work the encoder does. Slower ones make smaller files.
	// +kubebuilder:validation:Enum=ultrafast;superfast;veryfast;faster;fast;medium;slow;slower;veryslow;placebo
	Preset string `json:"preset"`
	// Tune adapts the encoder to a kind of video, or to a measurement.
	// +kubebuilder:validation:Enum=film;animation;grain;stillimage;psnr;ssim;fastdecode
	Tune string `json:"tune,omitempty"`
	// CRF rules are checked in order; the first match on source width wins.
	// The last rule must have minWidth 0. Values go from 1 (best) to 51. They are
	// not those of x265: the same number means a different quality.
	// +kubebuilder:validation:MinItems=1
	// +kubebuilder:validation:MaxItems=16
	CRF []CRFRule `json:"crf"`

	// Profile limits the encoder to what old devices can play. baseline is for
	// the oldest, main for those that cannot play the usual profile, high. It
	// is only allowed with the 8-bit pixelFormat.
	// +kubebuilder:validation:Enum=baseline;main
	Profile string `json:"profile,omitempty"`
	// Level is the highest that a device can play, as its manual says. A video
	// that is too large or has too many pictures per second for it is refused
	// and stays where it is. Without it, the encoder writes the level that
	// each video needs. It is text, so it needs quotes.
	// +kubebuilder:validation:Enum="3.0";"3.1";"3.2";"4.0";"4.1";"4.2"
	Level string `json:"level,omitempty"`

	// AQMode decides how bits are shared between flat and detailed areas.
	// AutoVarianceDark gives more to dark scenes, against banding.
	AQMode X264AQMode `json:"aqMode,omitempty"`
	// AQStrength is how strongly AQMode acts, from "0" to "3". It is text,
	// because Kubernetes advises against fractions in numbers.
	// +kubebuilder:validation:Pattern=`^([0-2](\.[0-9]{1,2})?|3(\.0{1,2})?)$`
	AQStrength string `json:"aqStrength,omitempty"`
	// PsyRd prefers a picture that looks as detailed as the source over one that
	// is mathematically closer. It needs preset fast or slower.
	PsyRd *X264PsyRd `json:"psyRd,omitempty"`
	// Deblock changes how much block edges are smoothed.
	Deblock *X264Deblock `json:"deblock,omitempty"`
	// BFrames is the most B-frames in a row. More save space and take longer.
	// +kubebuilder:validation:Minimum=0
	// +kubebuilder:validation:Maximum=16
	BFrames *int32 `json:"bframes,omitempty"`
	// Refs is how many earlier pictures the encoder may copy from, from 1 to
	// 16. More save a little space, take longer, and can be too many for old
	// devices. With a level, a video gets at most as many as the level allows
	// for its size.
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=16
	Refs int32 `json:"refs,omitempty"`
	// KeyframeSeconds is the longest time between two pictures that a player can
	// jump to. Without it, the encoder uses 250 pictures, about 10 seconds.
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=60
	KeyframeSeconds int32 `json:"keyframeSeconds,omitempty"`
}

// +kubebuilder:validation:Enum=Disabled;Variance;AutoVariance;AutoVarianceDark
type X264AQMode string

const (
	X264AQDisabled         X264AQMode = "Disabled"
	X264AQVariance         X264AQMode = "Variance"
	X264AQAutoVariance     X264AQMode = "AutoVariance"
	X264AQAutoVarianceDark X264AQMode = "AutoVarianceDark"
)

// X264PsyRd has both numbers that x264 expects together, each from "0" to
// "10". They are text, because Kubernetes advises against fractions in numbers.
type X264PsyRd struct {
	// RD is the strength while the encoder chooses how to store a block. The
	// encoder's own value is "1".
	// +kubebuilder:validation:Pattern=`^([0-9](\.[0-9]{1,2})?|10(\.0{1,2})?)$`
	RD string `json:"rd"`
	// Trellis is the strength while it rounds the numbers of a block. It keeps
	// fine detail and grain. The encoder's own value is "0".
	// +kubebuilder:validation:Pattern=`^([0-9](\.[0-9]{1,2})?|10(\.0{1,2})?)$`
	Trellis string `json:"trellis"`
}

// X264Deblock goes from -6 (sharper) to 6 (smoother). What is left out is 0.
type X264Deblock struct {
	// Alpha is the strength of the filter.
	// +kubebuilder:validation:Minimum=-6
	// +kubebuilder:validation:Maximum=6
	Alpha int32 `json:"alpha,omitempty"`
	// Beta decides which edges are filtered.
	// +kubebuilder:validation:Minimum=-6
	// +kubebuilder:validation:Maximum=6
	Beta int32 `json:"beta,omitempty"`
}
