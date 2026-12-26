package profile

import (
	"os"
	"reflect"
	"strings"
	"testing"

	"k8s.io/apimachinery/pkg/api/resource"
	"sigs.k8s.io/yaml"

	"github.com/Toastyice/ffkube/api/v1alpha1"
)

func TestShippedProfilesAreValid(t *testing.T) {
	for _, name := range []string{"anime-h265", "gameplay-h265", "example-all-options", "example-av1", "example-h264", "example-vp9", "example-prores", "example-ffv1", "example-copy"} {
		p, err := Load("../../profiles/" + name + ".yaml")
		if err != nil {
			t.Fatal(err)
		}
		if p.Name != name {
			t.Errorf("name %q, want %q", p.Name, name)
		}
	}
}

// The examples must not fall behind when an option is added. A profile has only one
// encoder, so each of the others has an example of its own.
func TestExamplesHaveEveryOption(t *testing.T) {
	spec := func(name string) v1alpha1.TranscodeProfileSpec {
		data, err := os.ReadFile("../../profiles/" + name + ".yaml")
		if err != nil {
			t.Fatal(err)
		}
		var p v1alpha1.TranscodeProfile // without the defaults that Load adds
		if err := yaml.UnmarshalStrict(data, &p); err != nil {
			t.Fatal(err)
		}
		return p.Spec
	}
	all := spec("example-all-options")
	all.Video.SVTAV1 = spec("example-av1").Video.SVTAV1
	all.Video.X264 = spec("example-h264").Video.X264
	all.Video.VP9 = spec("example-vp9").Video.VP9
	// Blocks without options have nothing that could be unset.
	all.Video.Copy, all.Video.FFV1 = &v1alpha1.CopySpec{}, &v1alpha1.FFV1Spec{}
	prores := spec("example-prores")
	all.Video.ProRes, all.Resources.Scratch = prores.Video.ProRes, prores.Resources.Scratch
	// The options of a skip rule are spread over several, because together they would
	// hardly match any file.
	var rule v1alpha1.SkipRule
	for _, r := range all.Skip {
		for i, v := range reflect.ValueOf(r).Fields() {
			if !v.IsZero() {
				reflect.ValueOf(&rule).Elem().FieldByIndex(i.Index).Set(v)
			}
		}
	}
	all.Skip = []v1alpha1.SkipRule{rule}
	for _, field := range unset(reflect.ValueOf(all), "spec") {
		t.Errorf("%s is not in the examples", field)
	}
}

// unset lists the fields that have no value. Of a list, it looks at the first
// entry.
func unset(v reflect.Value, path string) []string {
	switch {
	case v.Kind() == reflect.Struct && v.NumField() == 0:
		return nil
	case v.IsZero(), v.Kind() == reflect.Slice && v.Len() == 0:
		return []string{path}
	case v.Kind() == reflect.Pointer && v.Elem().Kind() == reflect.Struct:
		return unset(v.Elem(), path)
	case v.Kind() == reflect.Slice:
		return unset(v.Index(0), path+"[0]")
	case v.Kind() != reflect.Struct || v.Type() == reflect.TypeFor[resource.Quantity]():
		return nil
	}
	var out []string
	for i := range v.NumField() {
		out = append(out, unset(v.Field(i), path+"."+v.Type().Field(i).Name)...)
	}
	return out
}

func TestInvalidProfiles(t *testing.T) {
	good, err := os.ReadFile("../../profiles/anime-h265.yaml")
	if err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct{ old, new, want string }{
		"typo":            {"keepLanguages: [jpn]", "keepLanguage: [jpn]", "keepLanguage"},
		"preset":          {"preset: slow", "preset: slo", "preset"},
		"no catch-all":    {"minWidth: 0, ", "minWidth: 5, ", "minWidth 0"},
		"unreachable crf": {"minWidth: 1801", "minWidth: 0", "never match"},
		"pixel format":    {"yuv420p10le", "yuv444p", "pixelFormat"},
		"bitrate":         {"224k", "224", "bitrate"},
		"container":       {"container: mkv", "container: avi", "container"},
		"vmaf":            {"minSavingPercent: 5", "vmaf: { everyNthFrame: 101 }", "everyNthFrame"},
		"kind":            {"kind: TranscodeProfile", "kind: Pod", "expected"},
	} {
		t.Run(name, func(t *testing.T) {
			bad := strings.Replace(string(good), tc.old, tc.new, 1)
			if bad == string(good) {
				t.Fatal("test did not change the profile")
			}
			if _, err := Parse([]byte(bad)); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("got %v, want an error about %q", err, tc.want)
			}
		})
	}
}

func TestVMAFDefault(t *testing.T) {
	p, err := Load("../../profiles/anime-h265.yaml")
	if err != nil || p.Spec.Verify.VMAF != nil {
		t.Fatalf("VMAF must be off by default: %v", err)
	}
	p.Spec.Verify.VMAF = &v1alpha1.VMAFSpec{}
	if err := Prepare(&p.Spec); err != nil || p.Spec.Verify.VMAF.EveryNthFrame != 5 {
		t.Errorf("%+v, %v", p.Spec.Verify.VMAF, err)
	}
}
