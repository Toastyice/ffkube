package v1alpha1

import (
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

const KindTranscodeProfile = "TranscodeProfile"

// TranscodeProfile describes how files are converted. A running conversion
// keeps the settings it was started with.
// +kubebuilder:object:root=true
// +kubebuilder:resource:categories=media
type TranscodeProfile struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec TranscodeProfileSpec `json:"spec"`
}

// +kubebuilder:validation:XValidation:rule="!has(self.video) || !has(self.video.copy) || !has(self.skip) || size(self.skip) == 0",message="skip has no use with video.copy, which never encodes the video"
// +kubebuilder:validation:XValidation:rule="!has(self.video) || !has(self.video.copy) || !has(self.verify) || (!has(self.verify.vmaf) && (!has(self.verify.minSavingPercent) || self.verify.minSavingPercent == 0))",message="verify.vmaf and verify.minSavingPercent have no use with video.copy, which never encodes the video"
// +kubebuilder:validation:XValidation:rule="!has(self.video) || !has(self.video.ffv1) || self.container == 'mkv'",message="video.ffv1 needs container mkv"
// +kubebuilder:validation:XValidation:rule="!has(self.video) || !has(self.video.ffv1) || !has(self.verify) || !has(self.verify.vmaf)",message="verify.vmaf has no use with video.ffv1, which is lossless"
// +kubebuilder:validation:XValidation:rule="!has(self.video) || !has(self.video.prores) || self.container != 'mp4'",message="video.prores needs container mov or mkv"
// +kubebuilder:validation:XValidation:rule="!has(self.video) || !(has(self.video.ffv1) || has(self.video.prores)) || (has(self.resources) && has(self.resources.scratch))",message="video.ffv1 and video.prores need resources.scratch, because their results can be many times larger than the source"
// +kubebuilder:validation:XValidation:rule="self.container != 'mov' || !has(self.video) || !(has(self.video.svtav1) || has(self.video.vp9))",message="container mov cannot store the videos of svtav1 and vp9"
// +kubebuilder:validation:XValidation:rule="self.container != 'mp4' || !has(self.audio) || !((has(self.audio.convertLossless) && self.audio.convertLossless.codec == 'pcm') || (has(self.audio.convertLossy) && self.audio.convertLossy.codec == 'pcm'))",message="audio codec pcm needs container mov or mkv"
// +kubebuilder:validation:XValidation:rule="(self.container in ['opus', 'm4a', 'mp3', 'flac']) != has(self.video)",message="video is required, but not allowed with the containers opus, m4a, mp3 and flac, which are for files with only audio"
// +kubebuilder:validation:XValidation:rule="!(self.container in ['opus', 'm4a', 'mp3', 'flac']) || !has(self.audio) || ((!has(self.audio.convertLossless) || self.audio.convertLossless.codec == (self.container == 'm4a' ? 'aac' : self.container)) && (!has(self.audio.convertLossy) || self.audio.convertLossy.codec == (self.container == 'm4a' ? 'aac' : self.container)))",message="the audio codec must be opus, mp3 or flac as in the name of the container, and aac for m4a"
// +kubebuilder:validation:XValidation:rule="!(self.container in ['opus', 'm4a', 'mp3', 'flac']) || ((!has(self.audio) || (!has(self.audio.addStereo) && !has(self.audio.defaultLanguages))) && (!has(self.subtitles) || (!has(self.subtitles.keepLanguages) && !has(self.subtitles.defaultLanguages) && !has(self.subtitles.whenUnsupported))) && !has(self.attachments) && (!has(self.verify) || (!has(self.verify.vmaf) && (!has(self.verify.minSavingPercent) || self.verify.minSavingPercent == 0))))",message="audio.addStereo, audio.defaultLanguages, subtitles, attachments, verify.vmaf and verify.minSavingPercent have no use with the containers opus, m4a, mp3 and flac, which store one audio track"
// +kubebuilder:validation:XValidation:rule="!(self.container in ['opus', 'm4a', 'mp3', 'flac']) || !has(self.skip) || self.skip.all(r, !has(r.codecs) && !has(r.minWidth) && !has(r.maxWidth) && !has(r.pixelFormats) && !has(r.hdr) && !has(r.interlaced))",message="with the containers opus, m4a, mp3 and flac, skip rules cannot ask about the video; audioCodecs is for the codec of the audio"
type TranscodeProfileSpec struct {
	// Container is the file format of the output. mkv stores nearly everything.
	// mp4 plays on more devices, but has no picture subtitles, fonts or styled
	// subtitles, and not every kind of audio. mov is for editing programs, and has
	// the same limits, but stores uncompressed audio. opus, m4a, mp3 and flac are for
	// music, podcasts and audiobooks: files without a video, and with one audio track.
	Container Container `json:"container"`
	// Skip selects files that are moved to the output unchanged. One matching rule
	// is enough.
	// +kubebuilder:validation:MaxItems=10
	// +listType=atomic
	Skip []SkipRule `json:"skip,omitempty"`

	// Video is required, except for files with only audio, see container.
	// +optional
	Video       VideoSpec        `json:"video,omitzero"`
	Audio       AudioSpec        `json:"audio,omitempty"`
	Subtitles   SubtitleSpec     `json:"subtitles,omitempty"`
	Attachments AttachmentPolicy `json:"attachments,omitempty"`
	Verify      VerifySpec       `json:"verify,omitempty"`

	// Resources of the conversion. What is not set comes from the operator.
	Resources ResourcesSpec `json:"resources,omitempty"`
}

// ResourcesSpec works as for any container, except for the local disk.
// +kubebuilder:validation:XValidation:rule="!has(self.scratch) || quantity(string(self.scratch)).compareTo(quantity('1Gi')) >= 0",message="scratch must be at least 1Gi; is the unit missing?"
// +kubebuilder:validation:XValidation:rule="!has(self.requests) || !has(self.limits) || !has(self.requests.cpu) || !has(self.limits.cpu) || quantity(string(self.requests.cpu)).compareTo(quantity(string(self.limits.cpu))) <= 0",message="requests.cpu must not be higher than limits.cpu"
// +kubebuilder:validation:XValidation:rule="!has(self.requests) || !has(self.limits) || !has(self.requests.memory) || !has(self.limits.memory) || quantity(string(self.requests.memory)).compareTo(quantity(string(self.limits.memory))) <= 0",message="requests.memory must not be higher than limits.memory"
type ResourcesSpec struct {
	// Requests are kept free for the conversion. A file waits until a node of
	// this size has no other conversion.
	Requests ResourceAmounts `json:"requests,omitempty"`
	// Limits are the most it may use. Without a CPU limit it uses all idle cores.
	// Above the memory limit it is stopped.
	Limits ResourceAmounts `json:"limits,omitempty"`
	// Scratch is the local disk for the result of one file, until it is checked
	// and copied to the share. Only workers with this much convert the file, and
	// a result that would need more is refused. Unset, it follows from the size of
	// each source. ffv1 and prores need it, because their results can be many times
	// larger than the source.
	Scratch *resource.Quantity `json:"scratch,omitempty"`
}

// +kubebuilder:validation:XValidation:rule="!has(self.cpu) || sign(quantity(string(self.cpu))) > 0",message="cpu must be more than 0"
// +kubebuilder:validation:XValidation:rule="!has(self.memory) || quantity(string(self.memory)).compareTo(quantity('256Mi')) >= 0",message="memory must be at least 256Mi; is the unit missing?"
type ResourceAmounts struct {
	CPU    *resource.Quantity `json:"cpu,omitempty"`
	Memory *resource.Quantity `json:"memory,omitempty"`
}

// +kubebuilder:validation:Enum=mkv;mp4;mov;opus;m4a;mp3;flac
type Container string

const (
	ContainerMKV Container = "mkv"
	ContainerMP4 Container = "mp4"
	ContainerMOV Container = "mov"

	ContainerOpus Container = "opus"
	ContainerM4A  Container = "m4a"
	ContainerMP3  Container = "mp3"
	ContainerFLAC Container = "flac"
)

// AudioOnly reports whether the format is for files without a video.
func (c Container) AudioOnly() bool {
	return c == ContainerOpus || c == ContainerM4A || c == ContainerMP3 || c == ContainerFLAC
}

// AudioCodec is the codec that ffkube puts into such a format.
func (c Container) AudioCodec() string {
	if c == ContainerM4A {
		return "aac"
	}
	return string(c)
}

// SkipRule matches a file if everything that is set in it is true. A fact that the
// file does not tell, such as its duration, never matches.
// +kubebuilder:validation:MinProperties=1
// +kubebuilder:validation:XValidation:rule="!has(self.minWidth) || !has(self.maxWidth) || self.minWidth <= self.maxWidth",message="minWidth must not be higher than maxWidth"
// +kubebuilder:validation:XValidation:rule="!has(self.maxSize) || sign(quantity(string(self.maxSize))) > 0",message="maxSize must be more than 0"
// +kubebuilder:validation:XValidation:rule="!has(self.maxDuration) || duration(self.maxDuration) > duration('0s')",message="maxDuration must be more than 0"
type SkipRule struct {
	// Codecs of the video, by the names of ffprobe, such as hevc, av1 or h264.
	// +kubebuilder:validation:MinItems=1
	// +kubebuilder:validation:MaxItems=32
	// +listType=atomic
	Codecs []string `json:"codecs,omitempty"`
	// MaxSize matches files that are smaller than this.
	MaxSize *resource.Quantity `json:"maxSize,omitempty"`
	// MaxBitrate matches files with at most this many bits per second, such as
	// 4M or 1500k. It is the size of the whole file by its duration, so it
	// includes the audio.
	// +kubebuilder:validation:Pattern=`^[1-9][0-9]{0,6}[kM]$`
	MaxBitrate string `json:"maxBitrate,omitempty"`
	// MinWidth matches videos that are at least this many pixels wide.
	// +kubebuilder:validation:Minimum=1
	MinWidth int32 `json:"minWidth,omitempty"`
	// MaxWidth matches videos that are at most this many pixels wide.
	// +kubebuilder:validation:Minimum=1
	MaxWidth int32 `json:"maxWidth,omitempty"`
	// MaxDuration matches files that are at most this long.
	// +kubebuilder:validation:Type=string
	// +kubebuilder:validation:MaxLength=32
	// +kubebuilder:validation:Pattern=`^([0-9]+(\.[0-9]+)?(ms|s|m|h))+$`
	MaxDuration *metav1.Duration `json:"maxDuration,omitempty"`
	// PixelFormats of the video, by the names of ffprobe. yuv420p has 8 bits,
	// yuv420p10le has 10.
	// +kubebuilder:validation:MinItems=1
	// +kubebuilder:validation:MaxItems=32
	// +listType=atomic
	PixelFormats []string `json:"pixelFormats,omitempty"`
	// Containers that the file may have now. A WebM file is not mkv.
	// +kubebuilder:validation:MinItems=1
	// +kubebuilder:validation:MaxItems=7
	// +listType=atomic
	Containers []Container `json:"containers,omitempty"`
	// HDR matches videos with one of these kinds of high dynamic range.
	// +kubebuilder:validation:MinItems=1
	// +kubebuilder:validation:MaxItems=4
	// +listType=atomic
	HDR []HDRFormat `json:"hdr,omitempty"`
	// AudioCodecs matches if every audio track has one of these, by the names of
	// ffprobe. There are two more names: pcm is every kind of PCM, and dts-hd is
	// DTS-HD MA, which dts does not include. A file without audio matches.
	// +kubebuilder:validation:MinItems=1
	// +kubebuilder:validation:MaxItems=32
	// +listType=atomic
	AudioCodecs []string `json:"audioCodecs,omitempty"`
	// Audio matches if at least one track has one of these. They lose their height
	// information in every conversion.
	// +kubebuilder:validation:MinItems=1
	// +kubebuilder:validation:MaxItems=2
	// +listType=atomic
	Audio []SpatialAudio `json:"audio,omitempty"`
	// Interlaced matches interlaced videos, or with false only the others. Warning:
	// labels in files are often wrong, so the converter has to decode about 400
	// frames of each file to check this. That takes some seconds per file, but only
	// if the rest of the rule matches.
	Interlaced *bool `json:"interlaced,omitempty"`
}

// HDRFormat is a kind of high dynamic range.
// +kubebuilder:validation:Enum=HDR10;HDR10Plus;HLG;DolbyVision
type HDRFormat string

const (
	HDRFormatHDR10       HDRFormat = "HDR10"
	HDRFormatHDR10Plus   HDRFormat = "HDR10Plus"
	HDRFormatHLG         HDRFormat = "HLG"
	HDRFormatDolbyVision HDRFormat = "DolbyVision"
)

// SpatialAudio is a kind of audio with height information.
// +kubebuilder:validation:Enum=Atmos;DTSX
type SpatialAudio string

const (
	SpatialAtmos SpatialAudio = "Atmos"
	SpatialDTSX  SpatialAudio = "DTSX"
)

// VideoSpec has settings for every encoder, and one block for the encoder
// itself. Options that only one encoder knows, and numbers that mean something
// else in each of them, belong in that block.
// +kubebuilder:validation:XValidation:rule="[has(self.x265), has(self.svtav1), has(self.x264), has(self.vp9), has(self.copy), has(self.ffv1), has(self.prores)].exists_one(set, set)",message="exactly one encoder block (x265, svtav1, x264, vp9, copy, ffv1 or prores) is required"
// +kubebuilder:validation:XValidation:rule="has(self.pixelFormat) == (has(self.x265) || has(self.svtav1) || has(self.x264) || has(self.vp9))",message="pixelFormat is required with x265, svtav1, x264 and vp9, and not allowed with copy, ffv1 and prores"
// +kubebuilder:validation:XValidation:rule="!has(self.copy) || !(has(self.maxWidth) || has(self.blackBars) || has(self.denoise) || has(self.hdr) || has(self.interlaced) || has(self.deinterlace))",message="maxWidth, blackBars, denoise, hdr, interlaced and deinterlace are not allowed with copy, which does not change the video"
// +kubebuilder:validation:XValidation:rule="!has(self.ffv1) || !(has(self.maxWidth) || has(self.denoise) || (has(self.blackBars) && self.blackBars != 'Keep') || (has(self.hdr) && self.hdr == 'ToneMap') || has(self.deinterlace) || (has(self.interlaced) && self.interlaced != 'Ignore'))",message="maxWidth, denoise, blackBars: Crop, hdr: ToneMap, deinterlace and interlaced other than Ignore are not allowed with ffv1, which keeps every pixel"
// +kubebuilder:validation:XValidation:rule="!has(self.hdr) || self.hdr != 'Keep' || has(self.ffv1) || has(self.prores) || (has(self.pixelFormat) && self.pixelFormat == 'yuv420p10le')",message="hdr Keep needs the 10-bit pixelFormat yuv420p10le"
// +kubebuilder:validation:XValidation:rule="!has(self.x264) || !has(self.x264.profile) || (has(self.pixelFormat) && self.pixelFormat == 'yuv420p')",message="x264.profile is only for the 8-bit pixelFormat yuv420p"
// +kubebuilder:validation:XValidation:rule="!has(self.deinterlace) || (has(self.interlaced) && self.interlaced == 'Deinterlace')",message="the deinterlace block needs interlaced: Deinterlace"
// +kubebuilder:validation:XValidation:rule="!has(self.targetVMAF) || has(self.x265) || has(self.svtav1) || has(self.x264) || has(self.vp9)",message="targetVMAF needs an encoder with a crf: x265, svtav1, x264 or vp9"
// +kubebuilder:validation:XValidation:rule="!has(self.targetVMAF) || !(has(self.x265) || has(self.x264)) || self.targetVMAF.maxCRF <= 51",message="targetVMAF.maxCRF must be at most 51 with x265 and x264"
// +kubebuilder:validation:XValidation:rule="!has(self.targetVMAF) || !has(self.svtav1) || !has(self.svtav1.filmGrain)",message="targetVMAF does not work with svtav1.filmGrain, because VMAF takes new grain for damage"
// +kubebuilder:validation:XValidation:rule="!has(self.denoise) || !has(self.svtav1) || !has(self.svtav1.filmGrain)",message="denoise does not work with svtav1.filmGrain, which needs the grain of the source to describe it"
type VideoSpec struct {
	// PixelFormat is yuv420p (8-bit) or yuv420p10le (10-bit). It is required with
	// x265, svtav1, x264 and vp9. The others decide it themselves.
	// +kubebuilder:validation:Enum=yuv420p;yuv420p10le
	PixelFormat string `json:"pixelFormat,omitempty"`
	// MaxWidth scales wider videos down. Smaller videos are never enlarged.
	// +kubebuilder:validation:Minimum=2
	// +kubebuilder:validation:MultipleOf=2
	MaxWidth int32 `json:"maxWidth,omitempty"`

	// BlackBars decides about black bars around the picture that are part of the video. Keep
	// is the default. Crop cuts them off, if they are black from the first frame to the
	// last. maxWidth then counts for what is left, the width in crf for the original.
	BlackBars BlackBarsPolicy `json:"blackBars,omitempty"`

	// Denoise removes noise, such as the grain of old films and dark scenes, which makes files
	// much smaller. Fine texture gets lost, too: hardly any with Light, visibly with Strong.
	// Without it, the noise stays.
	Denoise DenoiseStrength `json:"denoise,omitempty"`

	// HDR decides about videos with high dynamic range. Refuse, the default, leaves
	// them where they are. Keep converts HDR10, and checks that colours and brightness
	// data are still there; it refuses the other kinds. ToneMap turns HDR10, HDR10+ and HLG
	// into normal videos (SDR), for screens without HDR. Dolby Vision is always refused.
	HDR HDRPolicy `json:"hdr,omitempty"`

	// Interlaced decides about videos whose frames are made of two half-pictures,
	// such as TV recordings and many DVDs. Ignore, the default, converts them like
	// any other, which can ruin them if they are also scaled. Refuse leaves them
	// where they are. Deinterlace makes one full picture of each frame. The last
	// two look at some frames of every file, which takes a few seconds.
	Interlaced InterlacedPolicy `json:"interlaced,omitempty"`
	// Deinterlace has details that rarely need a change. It is only allowed with
	// interlaced: Deinterlace.
	Deinterlace *DeinterlaceSpec `json:"deinterlace,omitempty"`

	// TargetVMAF chooses the crf for each file, instead of the same one for all. It
	// encodes short samples of the video with several values, and takes the highest
	// that still reaches the score. The rules in crf are where it starts, and what it
	// uses if it cannot measure, as for videos that stay HDR.
	TargetVMAF *TargetVMAFSpec `json:"targetVMAF,omitempty"`

	// Exactly one encoder block must be set. X265 makes H.265 videos.
	X265 *X265Spec `json:"x265,omitempty"`
	// SVTAV1 makes AV1 videos. They are often smaller than H.265 at the same
	// quality, but older devices cannot play them.
	SVTAV1 *SVTAV1Spec `json:"svtav1,omitempty"`
	// X264 makes H.264 videos. They are larger than H.265 or AV1 at the same
	// quality, but nearly every device can play them, also old ones. That is
	// only true for the 8-bit pixelFormat: with 10 bits, few devices can.
	X264 *X264Spec `json:"x264,omitempty"`
	// VP9 makes VP9 videos, for devices that play VP9 but not AV1. For everything
	// else AV1 is usually the better choice, and its encoder was faster in tests.
	VP9 *VP9Spec `json:"vp9,omitempty"`
	// Copy keeps the video exactly as it is, and only changes the container, the
	// audio and the subtitles: "copy: {}".
	Copy *CopySpec `json:"copy,omitempty"`
	// FFV1 makes lossless videos for archives: "ffv1: {}". They are many times
	// larger than H.264 or H.265, and few players know them.
	FFV1 *FFV1Spec `json:"ffv1,omitempty"`
	// ProRes makes videos for editing programs. They are many times larger than
	// H.264 or H.265.
	ProRes *ProResSpec `json:"prores,omitempty"`
}

// +kubebuilder:validation:Enum=Keep;Crop
type BlackBarsPolicy string

const (
	BlackBarsKeep BlackBarsPolicy = "Keep"
	BlackBarsCrop BlackBarsPolicy = "Crop"
)

// +kubebuilder:validation:Enum=Light;Medium;Strong
type DenoiseStrength string

const (
	DenoiseLight  DenoiseStrength = "Light"
	DenoiseMedium DenoiseStrength = "Medium"
	DenoiseStrong DenoiseStrength = "Strong"
)

// +kubebuilder:validation:Enum=Refuse;Keep;ToneMap
type HDRPolicy string

const (
	HDRRefuse  HDRPolicy = "Refuse"
	HDRKeep    HDRPolicy = "Keep"
	HDRToneMap HDRPolicy = "ToneMap"
)

// +kubebuilder:validation:Enum=Ignore;Refuse;Deinterlace
type InterlacedPolicy string

const (
	InterlacedIgnore      InterlacedPolicy = "Ignore"
	InterlacedRefuse      InterlacedPolicy = "Refuse"
	InterlacedDeinterlace InterlacedPolicy = "Deinterlace"
)

type DeinterlaceSpec struct {
	// Filter fills in the missing lines. The names are those of ffmpeg. bwdif is
	// the default and a good choice. yadif is older and very common. w3fdif was made
	// by the BBC. estdif follows slanted edges and needs much more CPU time.
	Filter DeinterlaceFilter `json:"filter,omitempty"`
	// Output decides which pictures the result has. SameRate, the default, makes one
	// of every two half-pictures. DoubleRate makes one of each, so motion stays as
	// smooth as on TV, but encoding takes twice as long. RestoreFilm is for films on
	// NTSC DVDs: it finds the original 24 pictures per second, and refuses
	// interlaced videos that were not made from film.
	Output DeinterlaceOutput `json:"output,omitempty"`
}

// +kubebuilder:validation:Enum=SameRate;DoubleRate;RestoreFilm
type DeinterlaceOutput string

const (
	DeinterlaceSameRate    DeinterlaceOutput = "SameRate"
	DeinterlaceDoubleRate  DeinterlaceOutput = "DoubleRate"
	DeinterlaceRestoreFilm DeinterlaceOutput = "RestoreFilm"
)

// +kubebuilder:validation:Enum=bwdif;yadif;w3fdif;estdif
type DeinterlaceFilter string

const (
	DeinterlaceBwdif  DeinterlaceFilter = "bwdif"
	DeinterlaceYadif  DeinterlaceFilter = "yadif"
	DeinterlaceW3fdif DeinterlaceFilter = "w3fdif"
	DeinterlaceEstdif DeinterlaceFilter = "estdif"
)

// TargetVMAFSpec says how good the video must look, and how far the crf may go. The
// limits matter: VMAF was made for films, and can be wrong about a video.
// +kubebuilder:validation:XValidation:rule="self.minCRF <= self.maxCRF",message="minCRF must not be higher than maxCRF"
type TargetVMAFSpec struct {
	// Score that the samples must reach on average. 100 is the same as the original.
	// +kubebuilder:validation:Minimum=50
	// +kubebuilder:validation:Maximum=99
	Score int32 `json:"score"`
	// MinCRF is the best quality that may be used, also if the score needs more.
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=63
	MinCRF int32 `json:"minCRF"`
	// MaxCRF is the lowest quality that may be used, also if the score allows more.
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=63
	MaxCRF int32 `json:"maxCRF"`
}

// CRFRule sets the quality for videos of at least MinWidth. How far Value may
// go depends on the encoder.
type CRFRule struct {
	// +kubebuilder:validation:Minimum=0
	MinWidth int32 `json:"minWidth"`
	// +kubebuilder:validation:Minimum=0
	Value int32 `json:"value"`
}

// +kubebuilder:validation:Enum=KeepAll;Fail
type NoMatchPolicy string

const (
	NoMatchKeepAll NoMatchPolicy = "KeepAll"
	NoMatchFail    NoMatchPolicy = "Fail"
)

type SubtitleSpec struct {
	// KeepLanguages works as for audio, but if nothing matches, no
	// subtitles are kept.
	KeepLanguages []string `json:"keepLanguages,omitempty"`
	// DefaultLanguages works as for audio. Subtitles that translate only signs or
	// songs are never chosen, those for the hard of hearing only if there are no others.
	// +kubebuilder:validation:MinItems=1
	// +kubebuilder:validation:MaxItems=20
	DefaultLanguages []string `json:"defaultLanguages,omitempty"`
	// WhenUnsupported applies to subtitles in a wanted language that the container
	// cannot store, such as picture subtitles in mp4. Remove, the default, leaves
	// them out with a warning. Fail refuses the file, which stays where it is.
	WhenUnsupported UnsupportedPolicy `json:"whenUnsupported,omitempty"`
}

// +kubebuilder:validation:Enum=Remove;Fail
type UnsupportedPolicy string

const (
	UnsupportedRemove UnsupportedPolicy = "Remove"
	UnsupportedFail   UnsupportedPolicy = "Fail"
)

// +kubebuilder:validation:Enum=Keep;Remove
type AttachmentPolicy string

const (
	AttachmentsKeep   AttachmentPolicy = "Keep"
	AttachmentsRemove AttachmentPolicy = "Remove"
)

// +kubebuilder:validation:XValidation:rule="!has(self.maxDurationDrift) || duration(self.maxDurationDrift) > duration('0s')",message="maxDurationDrift must be more than 0"
type VerifySpec struct {
	// MaxDurationDrift is how far the output may differ from the source.
	// Default 2s.
	// +kubebuilder:validation:Type=string
	// +kubebuilder:validation:MaxLength=32
	// +kubebuilder:validation:Pattern=`^([0-9]+(\.[0-9]+)?(ms|s|m|h))+$`
	MaxDurationDrift *metav1.Duration `json:"maxDurationDrift,omitempty"`
	// MinSavingPercent keeps the original video if re-encoding a file that
	// already has the target codec saves less than this. 0 disables it.
	// +kubebuilder:validation:Minimum=0
	// +kubebuilder:validation:Maximum=99
	MinSavingPercent int32 `json:"minSavingPercent,omitempty"`
	// VMAF measures how close the new video looks to the original. It is off
	// unless this block is set; "vmaf: {}" uses the defaults. The score is only
	// shown, it never decides what happens to a file.
	VMAF *VMAFSpec `json:"vmaf,omitempty"`
}

type VMAFSpec struct {
	// EveryNthFrame is how many frames share one measurement. 1 measures
	// every frame and takes longest.
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=100
	// +kubebuilder:default=5
	EveryNthFrame int32 `json:"everyNthFrame,omitempty"`
}

// +kubebuilder:object:root=true
type TranscodeProfileList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []TranscodeProfile `json:"items"`
}
