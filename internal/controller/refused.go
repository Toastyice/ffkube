package controller

import (
	"errors"
	"fmt"
	"net/http"
	"sync"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"

	"github.com/Toastyice/ffkube/api/v1alpha1"
)

const (
	// refusedPause is how long a file waits after Kubernetes refused its Job.
	refusedPause = 5 * time.Minute
	// refusedInterval is when the library's next file is tried.
	refusedInterval = 10 * time.Second
)

// errRefused marks an error that isRefusal has judged.
var errRefused = errors.New("Kubernetes refuses the Job")

// refusals are the files whose Job Kubernetes refused. The queue notes them, and the
// TranscodeReconciler shows the reason. After a restart the queue finds out again.
type refusals struct {
	mu    sync.Mutex
	files map[types.UID]refusal
}

type refusal struct {
	reason string
	at     time.Time
}

func (r *refusals) add(uid types.UID, err error, now time.Time) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.files == nil {
		r.files = map[types.UID]refusal{}
	}
	r.files[uid] = refusal{reason: fmt.Sprintf("%.500s", err.Error()), at: now}
}

// keep forgets all files that no longer wait.
func (r *refusals) keep(waiting []*v1alpha1.Transcode) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.files) == 0 {
		return
	}
	left := map[types.UID]refusal{}
	for _, t := range waiting {
		if f, ok := r.files[t.UID]; ok {
			left[t.UID] = f
		}
	}
	r.files = left
}

func (r *refusals) paused(uid types.UID, now time.Time) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	f, ok := r.files[uid]
	return ok && now.Before(f.at.Add(refusedPause))
}

// reason is empty if the Job was not refused.
func (r *refusals) reason(uid types.UID) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.files[uid].reason
}

// isRefusal tells a Job that Kubernetes does not want, because of a quota, a policy or
// a webhook, from a problem that affects every request and soon passes.
func isRefusal(err error) bool {
	var status apierrors.APIStatus
	if !errors.As(err, &status) {
		return false
	}
	switch code := status.Status().Code; code {
	case http.StatusUnauthorized, http.StatusNotFound, http.StatusConflict, http.StatusTooManyRequests:
		return false
	default:
		// 500 is also the answer if a webhook cannot be reached.
		return code >= 400 && code <= 500
	}
}
