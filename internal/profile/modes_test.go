package profile

import (
	"encoding/json"
	"reflect"
	"testing"

	"sigs.k8s.io/yaml"

	"github.com/Toastyice/ffkube/api/v1alpha1"
)

// The operator prepares a profile and gives the result to the converter, which does
// it again. The defaults of the first time must be accepted the second time.
func TestPrepareTwice(t *testing.T) {
	const x265 = "x265: {preset: slow, crf: [{minWidth: 0, value: 20}]}"
	for name, text := range map[string]string{
		"old form":  "{container: mkv, video: {pixelFormat: yuv420p, " + x265 + "}}",
		"old, full": "{container: mp4, video: {pixelFormat: yuv420p10le, hdr: Keep, interlaced: Deinterlace, deinterlace: {}, " + x265 + "}, verify: {vmaf: {}, minSavingPercent: 5}}",
		"copy":      "{container: mov, video: {copy: {}}}",
		"ffv1":      "{container: mkv, video: {ffv1: {}}, resources: {scratch: 100Gi}}",
		"prores":    "{container: mov, video: {prores: {profile: HQ}}, resources: {scratch: 100Gi}}",
	} {
		t.Run(name, func(t *testing.T) {
			var once v1alpha1.TranscodeProfileSpec
			if err := yaml.UnmarshalStrict([]byte(text), &once); err != nil {
				t.Fatal(err)
			}
			if err := Prepare(&once); err != nil {
				t.Fatal(err)
			}
			data, err := json.Marshal(once) // as in the Job
			if err != nil {
				t.Fatal(err)
			}
			var twice v1alpha1.TranscodeProfileSpec
			if err := yaml.UnmarshalStrict(data, &twice); err != nil {
				t.Fatal(err)
			}
			if err := Prepare(&twice); err != nil {
				t.Fatalf("the second time: %v", err)
			}
			again, err := json.Marshal(twice)
			if err != nil || string(again) != string(data) {
				t.Errorf("changed from %s to %s, %v", data, again, err)
			}
			if copied := once.Video.Copy != nil; copied != (once.Video.HDR == "") || copied != (once.Video.Interlaced == "") {
				t.Errorf("hdr %q, interlaced %q", once.Video.HDR, once.Video.Interlaced)
			}
			if !reflect.DeepEqual(once.Video, twice.Video) {
				t.Errorf("%+v became %+v", once.Video, twice.Video)
			}
		})
	}
}
