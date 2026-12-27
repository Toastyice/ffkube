package plan

import "github.com/Toastyice/ffkube/api/v1alpha1"

// denoisers has the filter for each strength. hqdn3d takes hardly any time. In a test the
// slower nlmeans came closer to the picture without noise, but managed about 1 frame per
// second in Full HD.
//
// The numbers are for brightness and colour inside of a frame, and then between frames.
var denoisers = map[v1alpha1.DenoiseStrength]string{
	v1alpha1.DenoiseLight:  "hqdn3d=3:2:5:4",
	v1alpha1.DenoiseMedium: "hqdn3d=6:4:9:7",
	v1alpha1.DenoiseStrong: "hqdn3d=10:7:14:11",
}
