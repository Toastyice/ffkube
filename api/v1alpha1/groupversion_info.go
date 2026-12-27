// Package v1alpha1 holds the API types shared by the command-line converter
// and the operator.
// +kubebuilder:object:generate=true
// +groupName=ffkube.io
package v1alpha1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

const Group = "ffkube.io"

var (
	GroupVersion  = schema.GroupVersion{Group: Group, Version: "v1alpha1"}
	SchemeBuilder = runtime.NewSchemeBuilder(func(s *runtime.Scheme) error {
		s.AddKnownTypes(GroupVersion,
			&TranscodeProfile{}, &TranscodeProfileList{},
			&MediaLibrary{}, &MediaLibraryList{},
			&Transcode{}, &TranscodeList{},
			&FFmpegJob{}, &FFmpegJobList{})
		metav1.AddToGroupVersion(s, GroupVersion)
		return nil
	})
	AddToScheme = SchemeBuilder.AddToScheme
)
