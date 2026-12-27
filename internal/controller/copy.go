package controller

import (
	"k8s.io/apimachinery/pkg/api/resource"

	"github.com/Toastyice/ffkube/api/v1alpha1"
)

var copyMemoryRequest, copyMemoryLimit = resource.MustParse("256Mi"), resource.MustParse("1Gi")

// defaultsFor returns the settings of the operator for a kind of conversion. Copying a
// video or converting only audio needs far less memory than encoding one, so small nodes can do it too. The
// profile can still ask for more, see resourcesFor.
func (o *Options) defaultsFor(p *v1alpha1.TranscodeProfileSpec) *Options {
	if p.Video.Copy == nil && !p.Container.AudioOnly() {
		return o
	}
	c := *o
	if c.MemoryRequest.Cmp(copyMemoryRequest) > 0 {
		c.MemoryRequest = copyMemoryRequest
	}
	if c.MemoryLimit.IsZero() || c.MemoryLimit.Cmp(copyMemoryLimit) > 0 {
		c.MemoryLimit = copyMemoryLimit
	}
	return &c
}
