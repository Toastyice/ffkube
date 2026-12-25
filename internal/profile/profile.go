// Package profile loads and validates transcode profiles.
package profile

import (
	"cmp"
	"errors"
	"fmt"
	"os"
	"regexp"
	"time"

	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/yaml"

	"github.com/Toastyice/ffkube/api/v1alpha1"
)

var bitrateRE = regexp.MustCompile(`^[1-9][0-9]*k$`)

// Load reads a profile file, applies defaults and validates it. Unknown
// fields are errors, so that a typo cannot silently disable a rule.
func Load(path string) (*v1alpha1.TranscodeProfile, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	p, err := Parse(data)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return p, nil
}

func Parse(data []byte) (*v1alpha1.TranscodeProfile, error) {
	var p v1alpha1.TranscodeProfile
	if err := yaml.UnmarshalStrict(data, &p); err != nil {
		return nil, err
	}
	if p.APIVersion != v1alpha1.GroupVersion.String() || p.Kind != v1alpha1.KindTranscodeProfile {
		return nil, fmt.Errorf("expected %s %s, got %q %q", v1alpha1.GroupVersion, v1alpha1.KindTranscodeProfile, p.APIVersion, p.Kind)
	}
	if err := Prepare(&p.Spec); err != nil {
		return nil, err
	}
	return &p, nil
}

// Prepare applies defaults and validates.
func Prepare(s *v1alpha1.TranscodeProfileSpec) error {
	setDefaults(s)
	return validate(s)
}

func setDefaults(s *v1alpha1.TranscodeProfileSpec) {
	if s.Audio.WhenNoMatch == "" {
		s.Audio.WhenNoMatch = v1alpha1.NoMatchKeepAll
	}
	if s.Subtitles.WhenUnsupported == "" {
		s.Subtitles.WhenUnsupported = v1alpha1.UnsupportedRemove
	}
	if s.Attachments == "" {
		s.Attachments = v1alpha1.AttachmentsKeep
	}
	if s.Video.HDR == "" {
		s.Video.HDR = v1alpha1.HDRRefuse
	}
	if s.Video.Interlaced == "" {
		s.Video.Interlaced = v1alpha1.InterlacedIgnore
	}
	if d := s.Video.Deinterlace; d != nil {
		d.Filter = cmp.Or(d.Filter, v1alpha1.DeinterlaceBwdif)
		d.Output = cmp.Or(d.Output, v1alpha1.DeinterlaceSameRate)
	}
	if s.Verify.MaxDurationDrift == nil {
		s.Verify.MaxDurationDrift = &metav1.Duration{Duration: 2 * time.Second}
	}
	if v := s.Verify.VMAF; v != nil && v.EveryNthFrame == 0 {
		v.EveryNthFrame = 5
	}
}

// validate repeats the rules of the CRD, because the converter also reads
// profiles without an API server.
func validate(s *v1alpha1.TranscodeProfileSpec) error {
	var errs []error
	bad := func(format string, args ...any) { errs = append(errs, fmt.Errorf(format, args...)) }
	if s.Container != v1alpha1.ContainerMKV && s.Container != v1alpha1.ContainerMP4 {
		bad("spec.container: must be mkv or mp4")
	}
	if s.Skip != nil && (len(s.Skip.Codecs) == 0 || s.Skip.MaxSize.Sign() <= 0) {
		bad("spec.skip: codecs and a positive maxSize are required")
	}
	if s.Video.PixelFormat != "yuv420p" && s.Video.PixelFormat != "yuv420p10le" {
		bad("spec.video.pixelFormat: must be yuv420p or yuv420p10le")
	}
	if s.Video.MaxWidth < 0 || s.Video.MaxWidth%2 != 0 {
		bad("spec.video.maxWidth: must be a positive even number")
	}
	switch s.Video.HDR {
	case v1alpha1.HDRRefuse:
	case v1alpha1.HDRKeep:
		if s.Video.PixelFormat != "yuv420p10le" {
			bad("spec.video.hdr: Keep needs the 10-bit pixelFormat yuv420p10le")
		}
	default:
		bad("spec.video.hdr: must be Refuse or Keep")
	}
	switch s.Video.Interlaced {
	case v1alpha1.InterlacedIgnore, v1alpha1.InterlacedRefuse, v1alpha1.InterlacedDeinterlace:
	default:
		bad("spec.video.interlaced: must be Ignore, Refuse or Deinterlace")
	}
	if d := s.Video.Deinterlace; d != nil {
		if s.Video.Interlaced != v1alpha1.InterlacedDeinterlace {
			bad("spec.video.deinterlace: needs interlaced: Deinterlace")
		}
		switch d.Filter {
		case v1alpha1.DeinterlaceBwdif, v1alpha1.DeinterlaceYadif, v1alpha1.DeinterlaceW3fdif, v1alpha1.DeinterlaceEstdif:
		default:
			bad("spec.video.deinterlace.filter: must be bwdif, yadif, w3fdif or estdif")
		}
		switch d.Output {
		case v1alpha1.DeinterlaceSameRate, v1alpha1.DeinterlaceDoubleRate, v1alpha1.DeinterlaceRestoreFilm:
		default:
			bad("spec.video.deinterlace.output: must be SameRate, DoubleRate or RestoreFilm")
		}
	}
	encoders := 0
	for _, set := range []bool{s.Video.X265 != nil, s.Video.SVTAV1 != nil, s.Video.X264 != nil, s.Video.VP9 != nil} {
		if set {
			encoders++
		}
	}
	if encoders != 1 {
		bad("spec.video: exactly one encoder block (x265, svtav1, x264 or vp9) is required")
	}
	if s.Video.X265 != nil {
		validateX265(s.Video.X265, bad)
	}
	if s.Video.SVTAV1 != nil {
		validateSVTAV1(s.Video.SVTAV1, bad)
	}
	if s.Video.X264 != nil {
		validateX264(s.Video.X264, s.Video.PixelFormat, bad)
	}
	if s.Video.VP9 != nil {
		validateVP9(s.Video.VP9, bad)
	}
	validateAudio(&s.Audio, bad)
	if s.Subtitles.WhenUnsupported != v1alpha1.UnsupportedRemove && s.Subtitles.WhenUnsupported != v1alpha1.UnsupportedFail {
		bad("spec.subtitles.whenUnsupported: must be Remove or Fail")
	}
	if s.Attachments != v1alpha1.AttachmentsKeep && s.Attachments != v1alpha1.AttachmentsRemove {
		bad("spec.attachments: must be Keep or Remove")
	}
	if s.Verify.MaxDurationDrift.Duration <= 0 {
		bad("spec.verify.maxDurationDrift: must be positive")
	}
	if s.Verify.MinSavingPercent < 0 || s.Verify.MinSavingPercent > 99 {
		bad("spec.verify.minSavingPercent: must be 0 to 99")
	}
	if v := s.Verify.VMAF; v != nil && (v.EveryNthFrame < 1 || v.EveryNthFrame > 100) {
		bad("spec.verify.vmaf.everyNthFrame: must be 1 to 100")
	}
	validateResources(&s.Resources, bad)
	return errors.Join(errs...)
}

var leastMemory = resource.MustParse("256Mi")

func validateResources(r *v1alpha1.ResourcesSpec, bad func(string, ...any)) {
	for _, list := range []struct {
		name string
		v1alpha1.ResourceAmounts
	}{{"requests", r.Requests}, {"limits", r.Limits}} {
		if list.CPU != nil && list.CPU.Sign() <= 0 {
			bad("spec.resources.%s.cpu: must be more than 0", list.name)
		}
		if list.Memory != nil && list.Memory.Cmp(leastMemory) < 0 {
			bad("spec.resources.%s.memory: must be at least 256Mi; is the unit missing?", list.name)
		}
	}
	higher := func(a, b *resource.Quantity) bool { return a != nil && b != nil && a.Cmp(*b) > 0 }
	if higher(r.Requests.CPU, r.Limits.CPU) {
		bad("spec.resources.requests.cpu: must not be higher than limits.cpu")
	}
	if higher(r.Requests.Memory, r.Limits.Memory) {
		bad("spec.resources.requests.memory: must not be higher than limits.memory")
	}
}

// validateCRF checks the rules that all encoders share. lowest and highest
// are the values that this encoder allows.
func validateCRF(field string, rules []v1alpha1.CRFRule, lowest, highest int32, bad func(string, ...any)) {
	if len(rules) == 0 || rules[len(rules)-1].MinWidth != 0 {
		bad("%s: the last rule must have minWidth 0, so that every file matches", field)
	}
	if len(rules) > 16 {
		bad("%s: at most 16 rules are allowed", field)
	}
	for i, r := range rules {
		if r.Value < lowest || r.Value > highest {
			bad("%s[%d]: value must be %d to %d", field, i, lowest, highest)
		}
		if i > 0 && r.MinWidth >= rules[i-1].MinWidth {
			bad("%s[%d]: can never match, order rules from widest to narrowest", field, i)
		}
	}
}
