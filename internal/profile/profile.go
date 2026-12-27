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
	// What is not allowed must stay empty, because the result is validated again: first the
	// operator does this, then the converter with what the operator gave it.
	if !s.Container.AudioOnly() {
		s.Subtitles.WhenUnsupported = cmp.Or(s.Subtitles.WhenUnsupported, v1alpha1.UnsupportedRemove)
		s.Attachments = cmp.Or(s.Attachments, v1alpha1.AttachmentsKeep)
	}
	if s.Video.Copy == nil && !s.Container.AudioOnly() {
		s.Video.HDR = cmp.Or(s.Video.HDR, v1alpha1.HDRRefuse)
		s.Video.Interlaced = cmp.Or(s.Video.Interlaced, v1alpha1.InterlacedIgnore)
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
	switch s.Container {
	case v1alpha1.ContainerMKV:
	case v1alpha1.ContainerMP4:
		for name, e := range map[string]*v1alpha1.AudioEncodeSpec{"convertLossless": s.Audio.ConvertLossless, "convertLossy": lossyRule(&s.Audio)} {
			if e != nil && e.Codec == "pcm" {
				bad("spec.audio.%s.codec: pcm needs container mov or mkv", name)
			}
		}
	case v1alpha1.ContainerMOV:
		if s.Video.SVTAV1 != nil || s.Video.VP9 != nil {
			bad("spec.container: mov cannot store the videos of svtav1 and vp9")
		}
	case v1alpha1.ContainerOpus, v1alpha1.ContainerM4A, v1alpha1.ContainerMP3, v1alpha1.ContainerFLAC:
	default:
		bad("spec.container: must be mkv, mp4, mov, opus, m4a, mp3 or flac")
	}
	validateSkip(s.Skip, bad)
	if s.Container.AudioOnly() {
		validateAudioOnly(s, bad)
	} else {
		validateVideo(s, bad)
	}
	validateAudio(&s.Audio, bad)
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

// validateVideo checks everything that only a file with a video can have.
//
//nolint:gocognit // a flat list of independent checks
func validateVideo(s *v1alpha1.TranscodeProfileSpec, bad func(string, ...any)) {
	fixedFormat := s.Video.Copy != nil || s.Video.FFV1 != nil || s.Video.ProRes != nil
	switch {
	case fixedFormat && s.Video.PixelFormat != "":
		bad("spec.video.pixelFormat: is not allowed with copy, ffv1 and prores")
	case !fixedFormat && s.Video.PixelFormat != "yuv420p" && s.Video.PixelFormat != "yuv420p10le":
		bad("spec.video.pixelFormat: must be yuv420p or yuv420p10le")
	}
	if s.Video.MaxWidth < 0 || s.Video.MaxWidth%2 != 0 {
		bad("spec.video.maxWidth: must be a positive even number")
	}
	if b := s.Video.BlackBars; b != "" && b != v1alpha1.BlackBarsKeep && b != v1alpha1.BlackBarsCrop {
		bad("spec.video.blackBars: must be Keep or Crop")
	}
	if d := s.Video.Denoise; d != "" {
		if d != v1alpha1.DenoiseLight && d != v1alpha1.DenoiseMedium && d != v1alpha1.DenoiseStrong {
			bad("spec.video.denoise: must be Light, Medium or Strong")
		}
		if x := s.Video.SVTAV1; x != nil && x.FilmGrain != nil {
			bad("spec.video.denoise: does not work with svtav1.filmGrain, which needs the grain of the source")
		}
	}
	validateTarget(&s.Video, bad)
	switch s.Video.HDR {
	case "": // only left by setDefaults with copy
	case v1alpha1.HDRRefuse, v1alpha1.HDRToneMap:
	case v1alpha1.HDRKeep:
		if !fixedFormat && s.Video.PixelFormat != "yuv420p10le" {
			bad("spec.video.hdr: Keep needs the 10-bit pixelFormat yuv420p10le")
		}
	default:
		bad("spec.video.hdr: must be Refuse, Keep or ToneMap")
	}
	switch s.Video.Interlaced {
	case "": // only left by setDefaults with copy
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
	if s.Subtitles.WhenUnsupported != v1alpha1.UnsupportedRemove && s.Subtitles.WhenUnsupported != v1alpha1.UnsupportedFail {
		bad("spec.subtitles.whenUnsupported: must be Remove or Fail")
	}
	if s.Attachments != v1alpha1.AttachmentsKeep && s.Attachments != v1alpha1.AttachmentsRemove {
		bad("spec.attachments: must be Keep or Remove")
	}
	encoders := 0
	for _, set := range []bool{s.Video.X265 != nil, s.Video.SVTAV1 != nil, s.Video.X264 != nil, s.Video.VP9 != nil,
		s.Video.Copy != nil, s.Video.FFV1 != nil, s.Video.ProRes != nil} {
		if set {
			encoders++
		}
	}
	if encoders != 1 {
		bad("spec.video: exactly one encoder block (x265, svtav1, x264, vp9, copy, ffv1 or prores) is required")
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
	if s.Video.Copy != nil {
		validateCopy(s, bad)
	}
	if s.Video.FFV1 != nil {
		validateFFV1(s, bad)
	}
	if s.Video.ProRes != nil {
		validateProRes(s, bad)
	}
}

var leastMemory, leastScratch = resource.MustParse("256Mi"), resource.MustParse("1Gi")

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
	if r.Scratch != nil && r.Scratch.Cmp(leastScratch) < 0 {
		bad("spec.resources.scratch: must be at least 1Gi; is the unit missing?")
	}
	higher := func(a, b *resource.Quantity) bool { return a != nil && b != nil && a.Cmp(*b) > 0 }
	if higher(r.Requests.CPU, r.Limits.CPU) {
		bad("spec.resources.requests.cpu: must not be higher than limits.cpu")
	}
	if higher(r.Requests.Memory, r.Limits.Memory) {
		bad("spec.resources.requests.memory: must not be higher than limits.memory")
	}
}

func validateTarget(v *v1alpha1.VideoSpec, bad func(string, ...any)) {
	const field = "spec.video.targetVMAF"
	t := v.TargetVMAF
	if t == nil {
		return
	}
	if v.X265 == nil && v.SVTAV1 == nil && v.X264 == nil && v.VP9 == nil {
		bad(field + ": needs an encoder with a crf: x265, svtav1, x264 or vp9")
	}
	if t.Score < 50 || t.Score > 99 {
		bad(field + ".score: must be 50 to 99")
	}
	highest := int32(63)
	if v.X265 != nil || v.X264 != nil {
		highest = 51
	}
	if t.MinCRF < 1 || t.MaxCRF > highest || t.MinCRF > t.MaxCRF {
		bad(field+": minCRF and maxCRF must be 1 to %d, and minCRF not higher than maxCRF", highest)
	}
	if v.SVTAV1 != nil && v.SVTAV1.FilmGrain != nil {
		bad(field + ": does not work with svtav1.filmGrain, because VMAF takes new grain for damage")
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
