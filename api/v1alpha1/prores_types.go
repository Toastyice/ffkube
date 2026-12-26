package v1alpha1

// ProResSpec has the options of ProRes.
type ProResSpec struct {
	// Profile is the quality, from small to large files: Proxy, LT, Standard, HQ.
	Profile ProResProfile `json:"profile"`
}

// +kubebuilder:validation:Enum=Proxy;LT;Standard;HQ
type ProResProfile string

const (
	ProResProxy    ProResProfile = "Proxy"
	ProResLT       ProResProfile = "LT"
	ProResStandard ProResProfile = "Standard"
	ProResHQ       ProResProfile = "HQ"
)
