package convert

import (
	"context"
	"errors"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Toastyice/ffkube/api/v1alpha1"
	"github.com/Toastyice/ffkube/internal/media"
)

func TestTooLargeResult(t *testing.T) {
	t.Parallel()
	e := newEnv(t, animeClip, "ep.mkv", "gameplay-h265")
	e.req.Profile.Spec.Video.X265.CRF = []v1alpha1.CRFRule{{Value: 0}}
	e.req.KeepOriginal = true
	size := e.mustConvert().OutputBytes
	must(os.RemoveAll(e.req.Folders.Output))
	must(os.RemoveAll(e.req.Folders.Staging))

	e.conv.ScratchLimit = size / 2
	_, err := e.convert()
	if !errors.Is(err, ErrTooLarge) || !Permanent(err) || !strings.Contains(err.Error(), "resources.scratch") {
		t.Errorf("got %v", err)
	}
	e.untouched()

	e.conv.ScratchLimit = size + size/10
	e.mustConvert()
}

func TestScratchGuard(t *testing.T) {
	c := &Converter{FFmpeg: "sh", Log: slog.New(slog.DiscardHandler), ScratchLimit: 1000}
	run := func(ctx context.Context, room int64, script string) error {
		_, err := c.runFFmpeg(ctx, StageEncoding, []string{"-c", script}, media.Track{}, room)
		return err
	}
	const report = "echo total_size=N/A; echo progress=continue; echo total_size=1001; echo progress=continue; "
	began := time.Now()
	if err := run(t.Context(), 1000, report+"exec sleep 30"); !errors.Is(err, ErrTooLarge) {
		t.Errorf("still running: %v", err)
	}
	if took := time.Since(began); took > 10*time.Second {
		t.Errorf("it was stopped only after %s", took)
	}
	if err := run(t.Context(), 1000, report+"exit 0"); !errors.Is(err, ErrTooLarge) {
		t.Errorf("finished before it could be stopped: %v", err)
	}
	if err := run(t.Context(), 1001, report); err != nil {
		t.Errorf("just enough room: %v", err)
	}
	if err := run(t.Context(), math.MaxInt64, report); err != nil {
		t.Errorf("no limit: %v", err)
	}
	// A stopped pod says nothing about the file.
	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	if err := run(ctx, 1001, report+"exec sleep 30"); Permanent(err) || !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("cancelled: %v", err)
	}
}

func TestRoom(t *testing.T) {
	dir := t.TempDir()
	must(os.WriteFile(filepath.Join(dir, "other"), make([]byte, 300), 0o600))
	for limit, want := range map[int64]int64{0: math.MaxInt64, 1000: 700, 100: -200} {
		if got, err := (&Converter{ScratchLimit: limit}).room(dir); err != nil || got != want {
			t.Errorf("limit %d: got %d, %v, want %d", limit, got, err, want)
		}
	}
}
