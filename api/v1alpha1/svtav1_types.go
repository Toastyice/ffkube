package v1alpha1

// SVTAV1Spec has the options of SVT-AV1, an encoder for AV1. Those that are not
// set are decided by the preset. Names and ranges are explained at
// https://gitlab.com/AOMediaCodec/SVT-AV1/-/blob/master/Docs/Parameters.md.
// +kubebuilder:validation:XValidation:rule="self.crf[size(self.crf)-1].minWidth == 0",message="the last crf rule must have minWidth 0, so that every file matches"
// +kubebuilder:validation:XValidation:rule="self.crf.map(r, -r.minWidth).isSorted() && self.crf.all(a, self.crf.exists_one(b, b.minWidth == a.minWidth))",message="order crf rules from widest to narrowest, or some can never match"
// +kubebuilder:validation:XValidation:rule="self.crf.all(r, r.value >= 1 && r.value <= 63)",message="crf values must be 1 to 63"
// +kubebuilder:validation:XValidation:rule="!has(self.fastDecode) || self.fastDecode == 0 || self.preset <= 8",message="fastDecode has no effect with preset 9"
type SVTAV1Spec struct {
	// Preset is how much work the encoder does, from 1 to 9. Lower numbers make
	// smaller files and take longer. 4 to 6 suit most libraries.
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=9
	Preset int32 `json:"preset"`
	// CRF rules are checked in order; the first match on source width wins.
	// The last rule must have minWidth 0. Values go from 1 (best) to 63. They are
	// not those of x265: the same number means a different quality.
	// +kubebuilder:validation:MinItems=1
	// +kubebuilder:validation:MaxItems=16
	CRF []CRFRule `json:"crf"`

	// Tune decides what the encoder aims for: VQ for how it looks to people, PSNR
	// (the default) or SSIM for a good result in that measurement.
	Tune SVTAV1Tune `json:"tune,omitempty"`
	// FilmGrain describes the grain of the source instead of storing it. The player
	// then draws new grain that looks alike.
	FilmGrain *SVTAV1FilmGrain `json:"filmGrain,omitempty"`
	// VarianceBoost gives more bits to areas with little contrast, from 1 (mild) to
	// 4 (strong). Without it, this is off.
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=4
	VarianceBoost int32 `json:"varianceBoost,omitempty"`
	// LuminanceBias gives more bits to dark scenes, from 0 (off) to 100.
	// +kubebuilder:validation:Minimum=0
	// +kubebuilder:validation:Maximum=100
	LuminanceBias int32 `json:"luminanceBias,omitempty"`
	// ACBias prefers a picture that looks as detailed as the source over one that
	// is mathematically closer, from "0" (off) to "8". It is like psyRd in x265.
	// It is text, because Kubernetes advises against fractions in numbers.
	// +kubebuilder:validation:Pattern=`^([0-7](\.[0-9]{1,2})?|8(\.0{1,2})?)$`
	ACBias string `json:"acBias,omitempty"`
	// Sharpness goes from -7 (softer) to 7 (sharper).
	// +kubebuilder:validation:Minimum=-7
	// +kubebuilder:validation:Maximum=7
	Sharpness int32 `json:"sharpness,omitempty"`
	// FastDecode makes the video easier to play on weak devices, from 0 (off) to 2.
	// Very small videos, such as 640x360, stay the same.
	// +kubebuilder:validation:Minimum=0
	// +kubebuilder:validation:Maximum=2
	FastDecode int32 `json:"fastDecode,omitempty"`
	// KeyframeSeconds is the longest time between two pictures that a player can
	// jump to. Without it, the encoder uses 5 to 7 seconds.
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=60
	KeyframeSeconds int32 `json:"keyframeSeconds,omitempty"`
}

// +kubebuilder:validation:Enum=VQ;PSNR;SSIM
type SVTAV1Tune string

const (
	SVTAV1TuneVQ   SVTAV1Tune = "VQ"
	SVTAV1TunePSNR SVTAV1Tune = "PSNR"
	SVTAV1TuneSSIM SVTAV1Tune = "SSIM"
)

type SVTAV1FilmGrain struct {
	// Level goes from 1 to 50. More is for stronger grain.
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=50
	Level int32 `json:"level"`
	// Denoise removes the grain before encoding. That saves most space, but fine
	// detail can go with it.
	Denoise bool `json:"denoise,omitempty"`
}
