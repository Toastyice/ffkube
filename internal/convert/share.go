package convert

import (
	"context"
	"errors"
	"io"
	"os"
	"sync/atomic"
	"syscall"
	"time"
)

const (
	askShareEvery = 30 * time.Second
	sharePatience = time.Minute
)

// ShareWatch notices when the share stops answering. With the mount option "hard",
// ffmpeg then simply waits, and its progress looks as if it had frozen.
type ShareWatch struct{ silent atomic.Bool }

// Silent reports whether the share has not answered for a minute.
func (w *ShareWatch) Silent() bool { return w.silent.Load() }

// Watch asks the share until ctx ends.
func (w *ShareWatch) Watch(ctx context.Context, folder string) {
	w.watch(ctx, func() {
		// Unlike the data of a file, NFS never answers this from memory. An error is
		// an answer too; the conversion itself will report it.
		var st syscall.Statfs_t
		_ = syscall.Statfs(folder, &st)
	})
}

func (w *ShareWatch) watch(ctx context.Context, ask func()) {
	for ctx.Err() == nil {
		answered := make(chan struct{})
		// Not waited for if ctx ends, because the call may never return.
		go func() { defer close(answered); ask() }()
		select {
		case <-answered:
		case <-ctx.Done():
			return
		case <-time.After(sharePatience):
			w.silent.Store(true)
			select {
			case <-answered:
			case <-ctx.Done():
				return
			}
			w.silent.Store(false)
		}
		select {
		case <-ctx.Done():
		case <-time.After(askShareEvery):
		}
	}
}

// readAll finds out whether a file can be read to the end.
func readAll(ctx context.Context, path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if _, err := io.CopyN(io.Discard, f, 64<<20); errors.Is(err, io.EOF) {
			return nil
		} else if err != nil {
			return err
		}
	}
}
