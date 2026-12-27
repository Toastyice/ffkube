package v1alpha1

import metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

// FFmpegJob converts files once, with a profile or with ffmpeg arguments of your own. The
// originals stay where they are. It goes ahead of all files of libraries that still
// wait, but does not interrupt a running conversion.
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
// +kubebuilder:validation:XValidation:rule="self.inputs == oldSelf.inputs && self.outputPath == oldSelf.outputPath && self.stagingPath == oldSelf.stagingPath && has(self.claim) == has(oldSelf.claim) && (!has(self.claim) || self.claim == oldSelf.claim) && has(self.profileRef) == has(oldSelf.profileRef) && (!has(self.profileRef) || self.profileRef == oldSelf.profileRef) && has(self.args) == has(oldSelf.args) && (!has(self.args) || self.args == oldSelf.args)",message="only suspend and resources can be changed; delete the FFmpegJob and create it again"
// +kubebuilder:validation:XValidation:rule="has(self.profileRef) != has(self.args)",message="set either profileRef or args"
// +kubebuilder:validation:XValidation:rule="!has(self.profileRef) || (size(self.inputs) == 1 && 'file' in self.inputs)",message="with profileRef, inputs has only file"
// +kubebuilder:validation:XValidation:rule="!has(self.resources) || has(self.args)",message="resources is only for args; a profile has its own"
// +kubebuilder:validation:XValidation:rule="!has(self.args) || self.args[0] != 'ffmpeg'",message="args starts after the word ffmpeg"
type FFmpegJobSpec struct {
	// Claim is the PersistentVolumeClaim of the media share. Without it, this is the claim
	// of the operator. See claim of a MediaLibrary.
	// +kubebuilder:validation:MaxLength=253
	// +kubebuilder:validation:Pattern=`^[a-z0-9]([-a-z0-9.]*[a-z0-9])?$`
	Claim string `json:"claim,omitempty"`

	// Inputs are the files to read. A profile converts the one with the name file. With
	// args there can be more, with names of your choice.
	// +kubebuilder:validation:MinProperties=1
	// +kubebuilder:validation:MaxProperties=20
	// +kubebuilder:validation:XValidation:rule="self.all(name, name.matches('^[a-z0-9]([-a-z0-9]{0,30}[a-z0-9])?$'))",message="names of inputs have at most 32 lower case letters, digits and hyphens"
	Inputs map[string]SharePath `json:"inputs"`
	// OutputPath is the folder for the result. With a profile, the file gets the name of
	// the input, with the extension of the profile's container. An existing file is
	// never overwritten.
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=4096
	OutputPath string `json:"outputPath"`
	// StagingPath holds finished files until they are published. It must be on the
	// same filesystem as outputPath. Several FFmpegJobs can share it.
	// +kubebuilder:default=".ffkube-staging"
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=4096
	StagingPath string `json:"stagingPath,omitempty"`

	ProfileRef *ProfileRef `json:"profileRef,omitempty"`

	// Args are arguments for ffmpeg, instead of a profile. The operator must allow them.
	// $(inputs.NAME) stands for an input. ffmpeg runs in an empty folder and without
	// access to the network. All files that it leaves in this folder go to outputPath.
	// Nothing checks whether they are complete or play.
	// +kubebuilder:validation:MinItems=1
	// +kubebuilder:validation:MaxItems=500
	// +kubebuilder:validation:items:MaxLength=16384
	Args []string `json:"args,omitempty"`
	// Resources are like those of a profile, for args. Without scratch, the results
	// can have about twice the size of all inputs plus 1 GiB. A change counts from the
	// next start, such as a retry.
	Resources *ResourcesSpec `json:"resources,omitempty"`

	// Suspend stops the conversion, or keeps it from starting.
	Suspend bool `json:"suspend,omitempty"`
}

// +kubebuilder:validation:MinLength=1
// +kubebuilder:validation:MaxLength=4096
type SharePath string

type FFmpegJobStatus struct {
	TranscodeStatus `json:",inline"`

	// SourceBytes and SourceModTime are the version of the file that is converted. With
	// several inputs, they are the sum and the latest one. They are set once everything
	// is ready for a start.
	SourceBytes   int64        `json:"sourceBytes,omitempty"`
	SourceModTime *metav1.Time `json:"sourceModTime,omitempty"`
}

// +kubebuilder:object:root=true
type FFmpegJobList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []FFmpegJob `json:"items"`
}
