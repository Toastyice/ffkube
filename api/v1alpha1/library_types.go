package v1alpha1

import (
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

// MediaLibrary watches one folder on the media share. Deleting it also
// removes its queue and stops its running conversions.
// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:categories=media
// +kubebuilder:validation:XValidation:rule="size(self.metadata.name) <= 40",message="the name may have at most 40 characters"
// +kubebuilder:printcolumn:name="Profile",type=string,JSONPath=`.spec.profileRef.name`
// +kubebuilder:printcolumn:name="Priority",type=integer,JSONPath=`.spec.priority`
// +kubebuilder:printcolumn:name="Mode",type=string,JSONPath=`.spec.mode`
// +kubebuilder:printcolumn:name="Suspended",type=boolean,JSONPath=`.spec.suspend`
// +kubebuilder:printcolumn:name="Saved",type=string,JSONPath=`.status.statistics.saved`
// +kubebuilder:printcolumn:name="Ready",type=string,JSONPath=`.status.conditions[?(@.type=="Ready")].status`
// +kubebuilder:printcolumn:name="Message",type=string,JSONPath=`.status.conditions[?(@.type=="Ready")].message`
type MediaLibrary struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   MediaLibrarySpec   `json:"spec"`
	Status MediaLibraryStatus `json:"status,omitempty"`
}

// MediaLibrarySpec paths are relative to the media share. The four folders
// must not overlap.
type MediaLibrarySpec struct {
	ProfileRef ProfileRef `json:"profileRef"`

	// Mode Report only shows, in the status of each Transcode, what Convert
	// would do with the file. It changes no file. Conversions that already
	// run are finished.
	// +kubebuilder:default=Convert
	Mode LibraryMode `json:"mode,omitempty"`

	// Claim is the PersistentVolumeClaim of the media share with all four folders. Without
	// it, this is the claim of the operator. The operator must know any other one, from
	// media.moreClaims in the chart or its option --more-claims.
	// +kubebuilder:validation:MaxLength=253
	// +kubebuilder:validation:Pattern=`^[a-z0-9]([-a-z0-9.]*[a-z0-9])?$`
	Claim string `json:"claim,omitempty"`
	// +kubebuilder:validation:MinLength=1
	InputPath string `json:"inputPath"`
	// OutputPath may be the same for several libraries. An existing file is
	// never overwritten: the second one with the same name fails.
	// +kubebuilder:validation:MinLength=1
	OutputPath string `json:"outputPath"`
	// StagingPath holds finished files until they are published. Nothing
	// else may scan it.
	// +kubebuilder:validation:MinLength=1
	StagingPath string    `json:"stagingPath"`
	Trash       TrashSpec `json:"trash"`

	// Publish Folder publishes all files of a folder together, once each is converted. A
	// folder is one directly below the input folder, with everything in it. Other
	// programs then never see half of a folder. Until then the originals stay where they are,
	// and the results need space in the staging folder. Files that failed do not hold up the
	// others, unless only one is left. Files without a folder are published at once, as all are with File.
	// +kubebuilder:default=File
	Publish PublishMode `json:"publish,omitempty"`

	// Extensions to pick up, without a dot and in any case.
	// +kubebuilder:validation:MinItems=1
	Extensions []string `json:"extensions"`
	// Exclude ignores files and folders below the input folder. They stay where
	// they are. A pattern without a slash is a name anywhere, such as "*-sample.*" or
	// "Extras". One with a slash is a path from the input folder, where ** stands
	// for any number of folders. Upper and lower case are the same.
	// +kubebuilder:validation:MaxItems=64
	// +kubebuilder:validation:items:MaxLength=256
	// +kubebuilder:validation:items:Pattern=`^[^/]+(/[^/]+)*$`
	// +listType=atomic
	Exclude []string `json:"exclude,omitempty"`
	// MinSize ignores files that are smaller, such as samples.
	MinSize *resource.Quantity `json:"minSize,omitempty"`
	// MinAge ignores files until their modification time is this long ago. Many
	// programs keep the old time when they copy or download, and such a file is
	// not held back. There is no unit for days: 7 days are 168h.
	// +kubebuilder:validation:Type=string
	// +kubebuilder:validation:Pattern=`^([0-9]+(\.[0-9]+)?(ms|s|m|h))+$`
	MinAge *metav1.Duration `json:"minAge,omitempty"`
	// Priority decides which library goes first. Higher wins, and equal
	// priorities take the oldest file.
	Priority int32 `json:"priority,omitempty"`
	// MaxConversions is how many files of this library are converted at the same time, at
	// most. Without it, they can take every node. A lower number stops no conversion that
	// runs already. Reports do not count.
	// +kubebuilder:validation:Minimum=1
	MaxConversions int32 `json:"maxConversions,omitempty"`
	// +kubebuilder:default="1m"
	// +kubebuilder:validation:Type=string
	// +kubebuilder:validation:Pattern=`^([0-9]+(\.[0-9]+)?(ms|s|m|h))+$`
	ScanInterval metav1.Duration `json:"scanInterval,omitempty"`
	// SettleTime is how long a file must stay unchanged first.
	// +kubebuilder:default="2m"
	// +kubebuilder:validation:Type=string
	// +kubebuilder:validation:Pattern=`^([0-9]+(\.[0-9]+)?(ms|s|m|h))+$`
	SettleTime metav1.Duration `json:"settleTime,omitempty"`
	// Schedule limits when conversions start. Without it, they start at any time.
	Schedule *Schedule `json:"schedule,omitempty"`
	// Suspend stops scanning and starting. Running conversions finish.
	Suspend bool `json:"suspend,omitempty"`
}

// Schedule has the times at which conversions may start. One that runs is finished,
// also after the end of a window. Reports start at any time.
type Schedule struct {
	// TimeZone of all windows, such as Europe/Berlin or UTC.
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=64
	TimeZone string `json:"timeZone"`
	// Windows may overlap.
	// +kubebuilder:validation:MinItems=1
	// +kubebuilder:validation:MaxItems=16
	// +listType=atomic
	Windows []TimeWindow `json:"windows"`
}

// +kubebuilder:validation:XValidation:rule="self.start != self.end",message="start and end must differ; a whole day is 00:00 to 24:00"
type TimeWindow struct {
	// Days on which the window starts. Without any, it is every day.
	// +kubebuilder:validation:MaxItems=7
	// +listType=set
	Days []Weekday `json:"days,omitempty"`
	// Start is a time like 22:00.
	// +kubebuilder:validation:Pattern=`^([01][0-9]|2[0-3]):[0-5][0-9]$`
	Start string `json:"start"`
	// End is on the next day if it is earlier than start.
	// +kubebuilder:validation:Pattern=`^(([01][0-9]|2[0-3]):[0-5][0-9]|24:00)$`
	End string `json:"end"`
}

// +kubebuilder:validation:Enum=Monday;Tuesday;Wednesday;Thursday;Friday;Saturday;Sunday
type Weekday string

// +kubebuilder:validation:Enum=Report;Convert
type LibraryMode string

const (
	ModeReport  LibraryMode = "Report"
	ModeConvert LibraryMode = "Convert"
)

// +kubebuilder:validation:Enum=File;Folder
type PublishMode string

const (
	PublishFile   PublishMode = "File"
	PublishFolder PublishMode = "Folder"
)

type ProfileRef struct {
	// +kubebuilder:validation:MinLength=1
	Name string `json:"name"`
}

type TrashSpec struct {
	// +kubebuilder:validation:MinLength=1
	Path string `json:"path"`
	// Retention is how long originals are kept. Old ones are removed after
	// the next successful conversion. There is no unit for days: 7 days are 168h.
	// +kubebuilder:default="168h"
	// +kubebuilder:validation:Type=string
	// +kubebuilder:validation:Pattern=`^([0-9]+(\.[0-9]+)?(ms|s|m|h))+$`
	Retention metav1.Duration `json:"retention,omitempty"`
}

type MediaLibraryStatus struct {
	// +listType=map
	// +listMapKey=type
	Conditions []metav1.Condition `json:"conditions,omitempty"`
	// Files found by the last scan, including ones already queued.
	Files int32 `json:"files,omitempty"`
	// Statistics are totals since the library was created.
	Statistics LibraryStatistics `json:"statistics,omitzero"`
}

// LibraryStatistics counts each successful file once, at the next scan.
type LibraryStatistics struct {
	ConvertedFiles int64 `json:"convertedFiles,omitempty"`
	// MovedFiles were good enough already and moved without a change.
	MovedFiles int64 `json:"movedFiles,omitempty"`
	// SourceBytes is the size of the converted files before the conversion.
	SourceBytes int64 `json:"sourceBytes,omitempty"`
	// OutputBytes is the size of the same files afterwards.
	OutputBytes int64 `json:"outputBytes,omitempty"`
	// Saved is the difference as text, like "1.2 TB (43%)", or like
	// "-1.2 TB (4.2 times larger)" if the results need more space. The space is
	// free once the originals have left the trash.
	Saved string `json:"saved,omitempty"`
	// Counting has the UIDs of Transcodes that are already part of the totals,
	// but may not be marked as such yet.
	// +listType=atomic
	Counting []types.UID `json:"counting,omitempty"`
}

const ConditionReady = "Ready"

// +kubebuilder:object:root=true
type MediaLibraryList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []MediaLibrary `json:"items"`
}
