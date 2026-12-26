package controller

import (
	"context"
	"errors"
	"sync/atomic"
	"time"
)

// shareTimeout is how long a scan may go without a single new file or folder.
const shareTimeout = time.Minute

var errShareSilent = errors.New("the media share does not answer; scanning goes on when it does")

// shareScan runs scans in the background. With the mount option "hard", which protects
// files, a call to a NAS that is gone never returns, and nothing can end it from here.
// It would block the only worker, and with it all libraries, without a message.
type shareScan struct {
	// hung is closed when the scan that got stuck has ended. All libraries are on
	// one share, so until then no other one starts either.
	hung chan struct{}
}

// run calls walk, which must call step for each file or folder. A long scan is fine as
// long as it moves on.
func (s *shareScan) run(ctx context.Context, walk func(ctx context.Context, step func()) (*scanned, error)) (*scanned, error) {
	if s.hung != nil {
		select {
		case <-s.hung:
			s.hung = nil
		default:
			return nil, errShareSilent
		}
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel() // a stuck scan ends as soon as the share answers again
	var steps atomic.Int64
	var found *scanned
	var err error
	done := make(chan struct{})
	// Not waited for if it hangs, because that could take forever.
	go func() {
		defer close(done)
		found, err = walk(ctx, func() { steps.Add(1) })
	}()
	tick := time.NewTicker(shareTimeout)
	defer tick.Stop()
	for last := int64(0); ; {
		select {
		case <-done:
			return found, err
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-tick.C:
			now := steps.Load()
			if now == last {
				s.hung = done
				return nil, errShareSilent
			}
			last = now
		}
	}
}
