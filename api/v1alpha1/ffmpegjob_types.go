package v1alpha1

import metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

// FFmpegJob converts one file, once. The original stays where it is. It goes ahead of all
// files of libraries that still wait, but does not interrupt a running conversion.
// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:categories=media
// +kubebuilder:validation:XValidation:rule="size(self.metadata.name) <= 40",message="the name may have at most 40 characters"
// +kubebuilder:printcolumn:name="File",type=string,JSONPath=`.status.file`
// +kubebuilder:printcolumn:name="Profile",type=string,JSONPath=`.spec.profileRef.name`
// +kubebuilder:printcolumn:name="Phase",type=string,JSONPath=`.status.phase`
// +kubebuilder:printcolumn:name="Node",type=string,JSONPath=`.status.node`
// +kubebuilder:printcolumn:name="Progress",type=integer,JSONPath=`.status.progressPercent`
// +kubebuilder:printcolumn:name="Remaining",type=string,JSONPath=`.status.remaining`
// +kubebuilder:printcolumn:name="Output",type=string,JSONPath=`.status.output`
// +kubebuilder:printcolumn:name="Message",type=string,JSONPath=`.status.message`
// +kubebuilder:printcolumn:name="Stage",type=string,priority=1,JSONPath=`.status.stage`
// +kubebuilder:printcolumn:name="FPS",type=integer,priority=1,JSONPath=`.status.fps`
// +kubebuilder:printcolumn:name="Source",type=string,priority=1,JSONPath=`.status.sourceVideo`
// +kubebuilder:printcolumn:name="Result",type=string,priority=1,JSONPath=`.status.outputVideo`
// +kubebuilder:printcolumn:name="Saved",type=integer,priority=1,JSONPath=`.status.savedPercent`
// +kubebuilder:printcolumn:name="Duration",type=string,priority=1,JSONPath=`.status.duration`
// +kubebuilder:printcolumn:name="Age",type=date,priority=1,JSONPath=`.metadata.creationTimestamp`
type FFmpegJob struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   FFmpegJobSpec   `json:"spec"`
	Status FFmpegJobStatus `json:"status,omitempty"`
}

// FFmpegJobSpec paths are relative to the media share.
// +kubebuilder:validation:XValidation:rule="has(self.claim) == has(oldSelf.claim) && (!has(self.claim) || self.claim == oldSelf.claim) && self.inputs == oldSelf.inputs && self.outputPath == oldSelf.outputPath && self.stagingPath == oldSelf.stagingPath && self.profileRef == oldSelf.profileRef",message="only suspend can be changed; delete the FFmpegJob and create it again"
type FFmpegJobSpec struct {
	// Claim is the PersistentVolumeClaim of the media share. Without it, this is the claim
	// of the operator. See claim of a MediaLibrary.
	// +kubebuilder:validation:MaxLength=253
	// +kubebuilder:validation:Pattern=`^[a-z0-9]([-a-z0-9.]*[a-z0-9])?$`
	Claim string `json:"claim,omitempty"`

	Inputs FFmpegJobInputs `json:"inputs"`
	// OutputPath is the folder for the result. The file gets the name of the input, with
	// the extension of the profile's container. An existing file is never overwritten.
	// +kubebuilder:validation:MinLength=1
	OutputPath string `json:"outputPath"`
	// StagingPath holds the finished file until it is published. It must be on the
	// same filesystem as outputPath. Several FFmpegJobs can share it.
	// +kubebuilder:default=".ffkube-staging"
	// +kubebuilder:validation:MinLength=1
	StagingPath string `json:"stagingPath,omitempty"`

	ProfileRef ProfileRef `json:"profileRef"`

	// Suspend stops the conversion, or keeps it from starting.
	Suspend bool `json:"suspend,omitempty"`
}

type FFmpegJobInputs struct {
	// File to convert. It is only read.
	// +kubebuilder:validation:MinLength=1
	File string `json:"file"`
}

type FFmpegJobStatus struct {
	TranscodeStatus `json:",inline"`

	// SourceBytes and SourceModTime are the version of the file that is converted. They
	// are set once everything is ready for a start.
	SourceBytes   int64        `json:"sourceBytes,omitempty"`
	SourceModTime *metav1.Time `json:"sourceModTime,omitempty"`
}

// +kubebuilder:object:root=true
type FFmpegJobList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []FFmpegJob `json:"items"`
}
