package v1alpha1

type AudioSpec struct {
	// KeepLanguages lists the languages to keep. Empty keeps every track.
	// "und" means tracks without a language tag.
	KeepLanguages []string `json:"keepLanguages,omitempty"`
	// WhenNoMatch applies if no track has a listed language. Default KeepAll.
	WhenNoMatch NoMatchPolicy `json:"whenNoMatch,omitempty"`
	// DefaultLanguages decides which track starts by itself: the first normal one, no
	// commentary, in the first of these languages that the file has. All others lose
	// the mark. Unset, or if the file has none of them, the marks stay as they are.
	// +kubebuilder:validation:MinItems=1
	// +kubebuilder:validation:MaxItems=20
	DefaultLanguages []string `json:"defaultLanguages,omitempty"`
	// ConvertLossless re-encodes lossless tracks, such as TrueHD, DTS-HD MA, FLAC
	// and PCM. Unset copies them.
	ConvertLossless *AudioEncodeSpec `json:"convertLossless,omitempty"`
	// ConvertLossy re-encodes tracks that are already compressed, which costs a
	// little quality each time. Unset copies them.
	ConvertLossy *AudioLossySpec `json:"convertLossy,omitempty"`
	// AddStereo adds a stereo version of a surround track, for devices that cannot
	// play it. Each language gets at most one, and none if it has a stereo track
	// already. Commentary does not count. The surround track stays the default.
	AddStereo *AudioStereoSpec `json:"addStereo,omitempty"`
}

type AudioStereoSpec struct {
	// Codec: aac plays almost everywhere, opus sounds better for its size.
	// +kubebuilder:validation:Enum=aac;opus;ac3;eac3
	Codec string `json:"codec"`
	// Bitrate is for the whole track, such as 160k.
	// +kubebuilder:validation:Pattern=`^[1-9][0-9]*k$`
	Bitrate string `json:"bitrate"`
}

// AudioEncodeSpec says what a track becomes. A track that already has this codec
// and not too many channels is copied.
// +kubebuilder:validation:XValidation:rule="(self.codec in ['flac', 'pcm']) != has(self.bitrate)",message="bitrate is required, except for flac and pcm, which have none"
// +kubebuilder:validation:XValidation:rule="!has(self.surroundBitrate) || (!(self.codec in ['flac', 'pcm']) && !(has(self.maxChannels) && self.maxChannels == 2))",message="surroundBitrate has no effect with flac, pcm or maxChannels 2"
type AudioEncodeSpec struct {
	// Codec: opus sounds best for its size. aac plays almost everywhere. ac3 and
	// eac3 are for receivers, and store at most 6 channels (5.1). flac is lossless. pcm is not compressed at
	// all, for editing programs, and needs container mov or mkv.
	// +kubebuilder:validation:Enum=aac;opus;ac3;eac3;flac;pcm
	Codec string `json:"codec"`
	// Bitrate is for the whole track, such as 128k. More than the codec allows is
	// lowered to its limit.
	// +kubebuilder:validation:Pattern=`^[1-9][0-9]*k$`
	Bitrate string `json:"bitrate,omitempty"`
	// SurroundBitrate is used instead for tracks with more than two channels.
	// +kubebuilder:validation:Pattern=`^[1-9][0-9]*k$`
	SurroundBitrate string `json:"surroundBitrate,omitempty"`
	// MaxChannels mixes tracks with more channels down: 2 is stereo, 6 is 5.1.
	// Unset keeps the channels.
	// +kubebuilder:validation:Enum=2;6
	MaxChannels int32 `json:"maxChannels,omitempty"`
}

// +kubebuilder:validation:XValidation:rule="self.codec != 'flac'",message="convertLossy to flac makes files larger without sounding better"
type AudioLossySpec struct {
	// From lists the codecs to convert. dts means DTS without lossless data.
	// +kubebuilder:validation:MinItems=1
	// +kubebuilder:validation:MaxItems=16
	From []LossyAudioCodec `json:"from"`

	AudioEncodeSpec `json:",inline"`
}

// LossyAudioCodec is a codec by the name that ffprobe has for it.
// +kubebuilder:validation:Enum=aac;ac3;eac3;dts;mp2;mp3;opus;vorbis;wmav1;wmav2;wmapro
type LossyAudioCodec string
