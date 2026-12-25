package v1alpha1

// X265Spec has the options of x265. Those that are not set are decided by
// preset and tune. Names and ranges are explained at
// https://x265.readthedocs.io/en/master/cli.html.
//
// ffmpeg only warns about an option it does not know, and x265 ignores some
// that do not fit the preset. So the rules here refuse what would have no effect.
// +kubebuilder:validation:XValidation:rule="self.crf[size(self.crf)-1].minWidth == 0",message="the last crf rule must have minWidth 0, so that every file matches"
// +kubebuilder:validation:XValidation:rule="self.crf.map(r, -r.minWidth).isSorted() && self.crf.all(a, self.crf.exists_one(b, b.minWidth == a.minWidth))",message="order crf rules from widest to narrowest, or some can never match"
// +kubebuilder:validation:XValidation:rule="self.crf.all(r, r.value <= 51)",message="crf values must be 0 to 51"
// +kubebuilder:validation:XValidation:rule="!has(self.aqStrength) || !has(self.aqMode) || self.aqMode != 'Disabled'",message="aqStrength has no effect with aqMode Disabled"
// +kubebuilder:validation:XValidation:rule="!has(self.aqMode) || self.aqMode == 'Disabled' || has(self.aqStrength) || !(self.preset in ['ultrafast', 'superfast'] || (has(self.tune) && self.tune == 'psnr'))",message="aqMode also needs aqStrength here, because this preset or tune sets the strength to 0"
// +kubebuilder:validation:XValidation:rule="!has(self.psyRdoq) || self.preset in ['slow', 'slower', 'veryslow', 'placebo']",message="psyRdoq has no effect with presets faster than slow"
// +kubebuilder:validation:XValidation:rule="!has(self.bframes) || self.bframes <= 4 || self.preset != 'ultrafast'",message="preset ultrafast allows at most 4 bframes"
// +kubebuilder:validation:XValidation:rule="!has(self.bframes) || self.bframes == 0 || !has(self.tune) || self.tune != 'zerolatency'",message="tune zerolatency does not allow bframes"
type X265Spec struct {
	// +kubebuilder:validation:Enum=ultrafast;superfast;veryfast;faster;fast;medium;slow;slower;veryslow;placebo
	Preset string `json:"preset"`
	// +kubebuilder:validation:Enum=animation;grain;psnr;ssim;fastdecode;zerolatency
	Tune string `json:"tune,omitempty"`
	// CRF rules are checked in order; the first match on source width wins.
	// The last rule must have minWidth 0. Values go from 0 (best) to 51.
	// +kubebuilder:validation:MinItems=1
	// +kubebuilder:validation:MaxItems=16
	CRF []CRFRule `json:"crf"`

	// AQMode decides how bits are shared between flat and detailed areas.
	// AutoVarianceDark gives more to dark scenes, against banding.
	AQMode X265AQMode `json:"aqMode,omitempty"`
	// AQStrength is how strongly AQMode acts, from "0" to "3". It is text,
	// because Kubernetes advises against fractions in numbers.
	// +kubebuilder:validation:Pattern=`^([0-2](\.[0-9]{1,2})?|3(\.0{1,2})?)$`
	AQStrength string `json:"aqStrength,omitempty"`
	// PsyRd prefers a picture that looks as detailed as the source over one that
	// is mathematically closer, from "0" to "5".
	// +kubebuilder:validation:Pattern=`^([0-4](\.[0-9]{1,2})?|5(\.0{1,2})?)$`
	PsyRd string `json:"psyRd,omitempty"`
	// PsyRdoq keeps fine detail and grain, from "0" to "50". It needs preset
	// slow or slower.
	// +kubebuilder:validation:Pattern=`^([1-4]?[0-9](\.[0-9]{1,2})?|50(\.0{1,2})?)$`
	PsyRdoq string `json:"psyRdoq,omitempty"`
	// Deblock changes how much block edges are smoothed.
	Deblock *X265Deblock `json:"deblock,omitempty"`
	// SAO is a filter against ringing. Turning it off keeps more fine detail.
	SAO *bool `json:"sao,omitempty"`
	// StrongIntraSmoothing prevents banding in flat areas, but can blur them.
	StrongIntraSmoothing *bool `json:"strongIntraSmoothing,omitempty"`
	// BFrames is the most B-frames in a row. More save space and take longer.
	// +kubebuilder:validation:Minimum=0
	// +kubebuilder:validation:Maximum=8
	BFrames *int32 `json:"bframes,omitempty"`
}

// +kubebuilder:validation:Enum=Disabled;Variance;AutoVariance;AutoVarianceDark;AutoVarianceEdge
type X265AQMode string

const (
	X265AQDisabled         X265AQMode = "Disabled"
	X265AQVariance         X265AQMode = "Variance"
	X265AQAutoVariance     X265AQMode = "AutoVariance"
	X265AQAutoVarianceDark X265AQMode = "AutoVarianceDark"
	X265AQAutoVarianceEdge X265AQMode = "AutoVarianceEdge"
)

// X265Deblock goes from -6 (sharper) to 6 (smoother).
type X265Deblock struct {
	// TC is the strength of the filter.
	// +kubebuilder:validation:Minimum=-6
	// +kubebuilder:validation:Maximum=6
	TC int32 `json:"tc"`
	// Beta decides which edges are filtered.
	// +kubebuilder:validation:Minimum=-6
	// +kubebuilder:validation:Maximum=6
	Beta int32 `json:"beta"`
}
