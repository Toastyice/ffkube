package v1alpha1

import metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

// RetryAnnotation puts a failed or reported Transcode back into the queue. The
// operator removes it again. Any value works.
const RetryAnnotation = Group + "/retry"

// CountedAnnotation marks a Transcode that is part of the library's statistics.
const CountedAnnotation = Group + "/counted"

// JobFinalizer keeps a deleted Transcode until its pod is gone, so that the
// same file cannot be converted twice at the same time.
const JobFinalizer = Group + "/job"

// Transcode is the conversion of one file. The operator creates it.
// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:categories=media
// +kubebuilder:printcolumn:name="File",type=string,JSONPath=`.status.file`
// +kubebuilder:printcolumn:name="Phase",type=string,JSONPath=`.status.phase`
// +kubebuilder:printcolumn:name="Node",type=string,JSONPath=`.status.node`
// +kubebuilder:printcolumn:name="Progress",type=integer,JSONPath=`.status.progressPercent`
// +kubebuilder:printcolumn:name="FPS",type=integer,JSONPath=`.status.fps`
// +kubebuilder:printcolumn:name="Remaining",type=string,JSONPath=`.status.remaining`
// +kubebuilder:printcolumn:name="Saved",type=integer,JSONPath=`.status.savedPercent`
// +kubebuilder:printcolumn:name="Stage",type=string,priority=1,JSONPath=`.status.stage`
// +kubebuilder:printcolumn:name="Speed",type=string,priority=1,JSONPath=`.status.speed`
// +kubebuilder:printcolumn:name="Source",type=string,priority=1,JSONPath=`.status.sourceVideo`
// +kubebuilder:printcolumn:name="Result",type=string,priority=1,JSONPath=`.status.outputVideo`
// +kubebuilder:printcolumn:name="Duration",type=string,priority=1,JSONPath=`.status.duration`
// +kubebuilder:printcolumn:name="Average FPS",type=integer,priority=1,JSONPath=`.status.averageFps`
// +kubebuilder:printcolumn:name="CRF",type=integer,priority=1,JSONPath=`.status.crf`
// +kubebuilder:printcolumn:name="VMAF",type=string,priority=1,JSONPath=`.status.vmaf`
// +kubebuilder:printcolumn:name="Age",type=date,priority=1,JSONPath=`.metadata.creationTimestamp`
// +kubebuilder:printcolumn:name="Message",type=string,priority=1,JSONPath=`.status.message`
type Transcode struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   TranscodeSpec   `json:"spec"`
	Status TranscodeStatus `json:"status,omitempty"`
}

// +kubebuilder:validation:XValidation:rule="self.library == oldSelf.library && self.source == oldSelf.source && self.sourceBytes == oldSelf.sourceBytes && self.sourceModTime == oldSelf.sourceModTime",message="only suspend can be changed"
type TranscodeSpec struct {
	// +kubebuilder:validation:MinLength=1
	Library string `json:"library"`
	// Source is relative to the library's input folder.
	// +kubebuilder:validation:MinLength=1
	Source        string      `json:"source"`
	SourceBytes   int64       `json:"sourceBytes"`
	SourceModTime metav1.Time `json:"sourceModTime"`
	// Suspend stops this conversion, or keeps it from starting.
	Suspend bool `json:"suspend,omitempty"`
}

// +kubebuilder:validation:Enum=Pending;Running;Suspended;Held;Succeeded;Failed;Reported
type Phase string

const (
	PhasePending   Phase = "Pending"
	PhaseRunning   Phase = "Running"
	PhaseSuspended Phase = "Suspended"
	// PhaseHeld means that the file is converted and waits for others, see
	// MediaLibrarySpec.Publish.
	PhaseHeld      Phase = "Held"
	PhaseSucceeded Phase = "Succeeded"
	PhaseFailed    Phase = "Failed"
	// PhaseReported means that the library only reports, and has done so.
	PhaseReported Phase = "Reported"
)

func (p Phase) Finished() bool { return p == PhaseSucceeded || p == PhaseFailed || p == PhaseReported }

type TranscodeStatus struct {
	Phase Phase `json:"phase,omitempty"`
	// File is a short form of spec.source for lists.
	File    string `json:"file,omitempty"`
	Message string `json:"message,omitempty"`
	Node    string `json:"node,omitempty"`
	// StartTime is set once a conversion has started. From then on the
	// original may be in the trash. A report never sets it.
	StartTime      *metav1.Time `json:"startTime,omitempty"`
	CompletionTime *metav1.Time `json:"completionTime,omitempty"`

	TranscodeProgress `json:",inline"`

	// Action is converted, moved or resumed, or created for the args of an FFmpegJob.
	// In a report it is convert, move or refuse.
	Action string `json:"action,omitempty"`
	// Output is relative to the library's output folder.
	Output string `json:"output,omitempty"`
	// Trash is where the original is, relative to the trash folder. It is empty after
	// publish: Folder, where the original is below the day of completionTime.
	Trash        string `json:"trash,omitempty"`
	OutputBytes  int64  `json:"outputBytes,omitempty"`
	SavedPercent int32  `json:"savedPercent,omitempty"`
	// VideoKept means re-encoding was not worth it.
	VideoKept bool     `json:"videoKept,omitempty"`
	Warnings  []string `json:"warnings,omitempty"`

	// Dropped lists the tracks that a conversion would remove. Only in a
	// report; otherwise they are in the log.
	Dropped []string `json:"dropped,omitempty"`

	// SourceVideo is codec and size of the original, like "h264 2560x1440". For a file
	// without a video, it is the codec and channels of the audio, like "flac 2ch".
	SourceVideo string `json:"sourceVideo,omitempty"`
	// OutputVideo is codec and size of the result.
	OutputVideo string `json:"outputVideo,omitempty"`
	// Duration is the time from the first check to the published file.
	Duration *metav1.Duration `json:"duration,omitempty"`
	// Frames is how many video frames were encoded.
	Frames int64 `json:"frames,omitempty"`
	// AverageFPS is the encoding speed in frames per second.
	AverageFPS int32 `json:"averageFps,omitempty"`
	// CRF is what targetVMAF of the profile led to for this file.
	CRF int32 `json:"crf,omitempty"`
	// VMAF is the average likeness to the original, from 0 to 100. It is
	// text, because Kubernetes advises against fractions in numbers.
	VMAF string `json:"vmaf,omitempty"`
	// VMAFLow is the score that all but the worst 1% of frames reach.
	VMAFLow string `json:"vmafLow,omitempty"`
}

// TranscodeProgress is the state of a running conversion. Of these, a finished
// one keeps only progressPercent.
type TranscodeProgress struct {
	ProgressPercent int32 `json:"progressPercent,omitempty"`
	// Stage is Checking, Measuring, Sampling, Encoding or Copying, Verifying,
	// Comparing, Scoring or Publishing.
	Stage string `json:"stage,omitempty"`
	// FPS is how many frames per second were encoded so far, on average.
	FPS int32 `json:"fps,omitempty"`
	// Speed compares with playback: at 0.50x, one hour of video takes two.
	Speed string `json:"speed,omitempty"`
	// Remaining is the estimated time until the encoding or scoring ends.
	Remaining *metav1.Duration `json:"remaining,omitempty"`
}

// +kubebuilder:object:root=true
type TranscodeList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []Transcode `json:"items"`
}
