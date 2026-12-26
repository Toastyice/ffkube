package controller

import (
	"os"
	"strings"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/yaml"

	"github.com/Toastyice/ffkube/api/v1alpha1"
)

// Go cannot read an object with a duration that it does not know. The operator then
// sees none of the libraries, and does not start again. So the API server must refuse
// it.
func TestUnreadableDurationsAreRefused(t *testing.T) {
	if os.Getenv("KUBEBUILDER_ASSETS") == "" {
		t.Skip("KUBEBUILDER_ASSETS is not set, use make test")
	}
	p := plane()
	if p.err != nil {
		t.Fatal(p.err)
	}
	admin, err := client.New(p.cfg, client.Options{Scheme: p.scheme, FieldValidation: metav1.FieldValidationStrict})
	if err != nil {
		t.Fatal(err)
	}
	const library = `apiVersion: ffkube.io/v1alpha1
kind: MediaLibrary
metadata: {name: rules, namespace: default}
spec: {profileRef: {name: p}, inputPath: in, outputPath: out, stagingPath: staging, extensions: [mkv], trash: {path: trash}}
`
	const profile = `apiVersion: ffkube.io/v1alpha1
kind: TranscodeProfile
metadata: {name: rules, namespace: default}
spec: {container: mkv, video: {pixelFormat: yuv420p, x265: {preset: slow, crf: [{minWidth: 0, value: 20}]}}, verify: {}, skip: [{codecs: [hevc]}]}
`
	for _, field := range []struct{ name, text, old, new string }{
		{"retention", library, "path: trash", "path: trash, retention: "},
		{"scanInterval", library, "extensions: [mkv]", "extensions: [mkv], scanInterval: "},
		{"settleTime", library, "extensions: [mkv]", "extensions: [mkv], settleTime: "},
		{"minAge", library, "extensions: [mkv]", "extensions: [mkv], minAge: "},
		{"maxDuration", profile, "codecs: [hevc]", "codecs: [hevc], maxDuration: "},
		{"maxDurationDrift", profile, "verify: {", "verify: {maxDurationDrift: "},
	} {
		for value, valid := range map[string]bool{
			"168h": true, "1m": true, "1h30m": true, "168h0m0s": true, "1.5s": true, "500ms": true,
			"7d": false, "1 minute": false, "1w": false, `"5"`: false, `""`: false, "-1h": false,
		} {
			text := strings.Replace(field.text, field.old, field.new+value, 1)
			if text == field.text {
				t.Fatal("the test did not change the object")
			}
			var o unstructured.Unstructured
			if err := yaml.Unmarshal([]byte(text), &o.Object); err != nil {
				t.Fatal(err)
			}
			err := admin.Create(t.Context(), &o, client.DryRunAll)
			if (err == nil) != valid {
				t.Errorf("%s: %s: got %v, want valid = %v", field.name, value, err, valid)
			}
			// What the API server accepts, the operator must be able to read.
			var lib v1alpha1.MediaLibrary
			var prof v1alpha1.TranscodeProfile
			if err == nil && yaml.Unmarshal([]byte(text), map[string]any{library: &lib, profile: &prof}[field.text]) != nil {
				t.Errorf("%s: %s: accepted, but not readable", field.name, value)
			}
		}
	}
}
