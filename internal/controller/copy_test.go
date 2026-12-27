package controller

import (
	"testing"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"

	"github.com/Toastyice/ffkube/api/v1alpha1"
)

func TestCopyNeedsLittleMemory(t *testing.T) {
	copying := v1alpha1.VideoSpec{Copy: &v1alpha1.CopySpec{}}
	set := func(m string) v1alpha1.ResourceAmounts {
		q := resource.MustParse(m)
		return v1alpha1.ResourceAmounts{Memory: &q}
	}
	for _, tc := range []struct {
		name               string
		video              v1alpha1.VideoSpec
		resources          v1alpha1.ResourcesSpec
		operatorRequest    string
		operatorLimit      string
		wantRequest, limit string
	}{
		{"encoding", v1alpha1.VideoSpec{X265: &v1alpha1.X265Spec{}}, v1alpha1.ResourcesSpec{}, "3Gi", "8Gi", "3Gi", "8Gi"},
		{"copy", copying, v1alpha1.ResourcesSpec{}, "3Gi", "8Gi", "256Mi", "1Gi"},
		{"smaller operator settings stay", copying, v1alpha1.ResourcesSpec{}, "128Mi", "512Mi", "128Mi", "512Mi"},
		{"no limit in the operator", copying, v1alpha1.ResourcesSpec{}, "3Gi", "0", "256Mi", "1Gi"},
		{"profile sets both", copying, v1alpha1.ResourcesSpec{Requests: set("2Gi"), Limits: set("4Gi")}, "3Gi", "8Gi", "2Gi", "4Gi"},
		{"profile sets a large request", copying, v1alpha1.ResourcesSpec{Requests: set("2Gi")}, "3Gi", "8Gi", "2Gi", "2Gi"},
		{"profile sets a limit", copying, v1alpha1.ResourcesSpec{Limits: set("2Gi")}, "3Gi", "8Gi", "256Mi", "2Gi"},
	} {
		o := &Options{CPURequest: resource.MustParse("2"), MemoryRequest: resource.MustParse(tc.operatorRequest), MemoryLimit: resource.MustParse(tc.operatorLimit)}
		r := o.defaultsFor(&v1alpha1.TranscodeProfileSpec{Video: tc.video}).resourcesFor(&tc.resources, gib)
		request, limit := r.Requests[corev1.ResourceMemory], r.Limits[corev1.ResourceMemory]
		if request.String() != tc.wantRequest || limit.String() != tc.limit || r.Requests.Cpu().String() != "2" {
			t.Errorf("%s: got %s/%s, want %s/%s", tc.name, request.String(), limit.String(), tc.wantRequest, tc.limit)
		}
		if o.MemoryRequest.String() != tc.operatorRequest {
			t.Errorf("%s: changed the settings of the operator", tc.name)
		}
	}
}

// The Job must have the same settings as the queue calculates with.
func TestCopyJobMemory(t *testing.T) {
	o := &Options{MemoryRequest: resource.MustParse("3Gi"), MemoryLimit: resource.MustParse("8Gi")}
	prof := &v1alpha1.TranscodeProfile{Spec: v1alpha1.TranscodeProfileSpec{Video: v1alpha1.VideoSpec{Copy: &v1alpha1.CopySpec{}}}}
	job, err := newJob(o, &v1alpha1.Transcode{}, &v1alpha1.MediaLibrary{}, prof)
	if err != nil {
		t.Fatal(err)
	}
	r := job.Spec.Template.Spec.Containers[0].Resources
	if r.Requests.Memory().String() != "256Mi" || r.Limits.Memory().String() != "1Gi" {
		t.Errorf("%+v", r)
	}
}

func TestAudioNeedsLittleMemory(t *testing.T) {
	o := &Options{MemoryRequest: resource.MustParse("3Gi"), MemoryLimit: resource.MustParse("8Gi")}
	for container, want := range map[v1alpha1.Container]string{"opus": "256Mi", "m4a": "256Mi", "mp3": "256Mi", "flac": "256Mi", "mkv": "3Gi", "mp4": "3Gi", "mov": "3Gi"} {
		r := o.defaultsFor(&v1alpha1.TranscodeProfileSpec{Container: container}).resourcesFor(&v1alpha1.ResourcesSpec{}, gib)
		if got := r.Requests.Memory().String(); got != want {
			t.Errorf("%s: got %s, want %s", container, got, want)
		}
	}
}
