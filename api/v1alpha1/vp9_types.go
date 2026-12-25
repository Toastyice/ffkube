package v1alpha1

// VP9Spec has the options of libvpx, an encoder for VP9. Those that are not set
// are decided by the encoder. It works in one pass with a constant quality.
// +kubebuilder:validation:XValidation:rule="self.crf[size(self.crf)-1].minWidth == 0",message="the last crf rule must have minWidth 0, so that every file matches"
// +kubebuilder:validation:XValidation:rule="self.crf.map(r, -r.minWidth).isSorted() && self.crf.all(a, self.crf.exists_one(b, b.minWidth == a.minWidth))",message="order crf rules from widest to narrowest, or some can never match"
// +kubebuilder:validation:XValidation:rule="self.crf.all(r, r.value <= 63)",message="crf values must be 0 to 63"
type VP9Spec struct {
	// Speed is how little work the encoder does, from 1 to 4. Lower numbers take
	// longer and give a better picture. In tests they also made larger files at
	// the same crf. The encoder calls it cpu-used. 0 and 5 are refused: 0 took
	// twice as long as 1 for nearly the same file, and 5 was slower than 4.
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=4
	Speed int32 `json:"speed"`
	// CRF rules are checked in order; the first match on source width wins.
	// The last rule must have minWidth 0. Values go from 0 (best) to 63. They are
	// not those of x265 or SVT-AV1: the same number means a different quality.
	// +kubebuilder:validation:MinItems=1
	// +kubebuilder:validation:MaxItems=16
	CRF []CRFRule `json:"crf"`

	// TuneContent tells the encoder what the video shows. Film keeps more of the
	// grain, and makes larger files.
	TuneContent VP9TuneContent `json:"tuneContent,omitempty"`
	// AQMode moves bits between the areas of a picture: Variance by how busy an
	// area is, Complexity by how hard it is to encode. Without it, this is off.
	AQMode VP9AQMode `json:"aqMode,omitempty"`
	// Sharpness goes from 0 (the default) to 7. Higher values keep more fine detail
	// and noise, and make much larger files.
	// +kubebuilder:validation:Minimum=0
	// +kubebuilder:validation:Maximum=7
	Sharpness int32 `json:"sharpness,omitempty"`
	// KeyframeSeconds is the longest time between two pictures that a player can
	// jump to. Without it, the encoder uses 128 frames, about 5 seconds.
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=60
	KeyframeSeconds int32 `json:"keyframeSeconds,omitempty"`
}

// +kubebuilder:validation:Enum=Film
type VP9TuneContent string

const VP9TuneContentFilm VP9TuneContent = "Film"

// +kubebuilder:validation:Enum=Variance;Complexity
type VP9AQMode string

const (
	VP9AQVariance   VP9AQMode = "Variance"
	VP9AQComplexity VP9AQMode = "Complexity"
)
