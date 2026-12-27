package convert

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Toastyice/ffkube/internal/media"
	"github.com/Toastyice/ffkube/internal/plan"
)

func TestShareWatch(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		var w ShareWatch
		var answer atomic.Int64
		go w.watch(ctx, func() { time.Sleep(time.Duration(answer.Load())) })
		time.Sleep(10 * time.Minute)
		if w.Silent() {
			t.Error("silent although it answers")
		}
		answer.Store(int64(time.Hour))
		time.Sleep(askShareEvery + sharePatience + time.Second)
		if !w.Silent() {
			t.Error("not noticed")
		}
		answer.Store(0)
		time.Sleep(time.Hour)
		if w.Silent() {
			t.Error("still silent after an answer")
		}
		cancel()
	})
}

// fakeFFprobe stops reading the packets early and still ends with exit code 0, as the
// real one does after a read error.
func (e *env) fakeFFprobe(then string) {
	path := filepath.Join(e.TempDir(), "ffprobe")
	script := fmt.Sprintf(`#!/bin/bash
case "$*" in *packet=*) if [ ! -e '%[1]s.once' ]; then
	touch '%[1]s.once'
	ffprobe "$@" | head -n 20
	%[2]s
	exit 0
fi;; esac
exec ffprobe "$@"
`, path, then)
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		e.Fatal(err)
	}
	e.conv.FFprobe = path
}

// A NAS that restarts must not make a healthy file count as damaged for good.
func TestReadErrorIsNotDamage(t *testing.T) {
	t.Parallel()
	t.Run("the share is back", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t, animeClip, "ep.mkv", "anime-h265")
		e.fakeFFprobe("")
		if _, err := e.convert(); err != nil {
			t.Fatal(err)
		}
		e.published("ep.mkv")
	})
	t.Run("the share is still gone", func(t *testing.T) {
		t.Parallel()
		if os.Getuid() == 0 {
			t.Skip("root can read every file")
		}
		e := newEnv(t, animeClip, "ep.mkv", "anime-h265")
		e.fakeFFprobe("chmod 000 '" + e.src() + "'")
		_, err := e.convert()
		if err == nil || Permanent(err) {
			t.Errorf("not tried again: %v", err)
		}
		e.untouched()
	})
	t.Run("while encoding", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t, animeClip, "ep.mkv", "anime-h265")
		// Many other messages first, because only a few are kept.
		e.fakeFFmpeg(`for i in {1..20}; do echo "message $i" >&2; done
echo "[in#0/matroska,webm @ 0x7f1e] Error during demuxing: I/O error" >&2
exec ffmpeg "${@:1:$#-1}" -t 3 "${@: -1}"`)
		_, err := e.convert()
		if err == nil || Permanent(err) {
			t.Errorf("not tried again: %v", err)
		}
		e.untouched()
	})
	t.Run("while encoding without a loss", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t, animeClip, "ep.mkv", "anime-h265")
		e.fakeFFmpeg(`echo "[in#0/matroska,webm @ 0x7f1e] [error] Read error" >&2
echo "[in#0/matroska,webm @ 0x7f1e] [error] Error during demuxing: I/O error" >&2`)
		_, err := e.conv.runFFmpeg(t.Context(), StageEncoding, []string{plan.LogLevels}, media.Track{}, 1<<40)
		if !errors.Is(err, errComplaint) {
			t.Fatal(err)
		}
		if err := sourceError(err); Permanent(err) {
			t.Errorf("not tried again: %v", err)
		}
	})
}

// A share that is full must not stay full because of the unfinished copy.
func TestFailedStagingLeavesNothing(t *testing.T) {
	t.Parallel()
	e := newEnv(t, animeClip, "ep.mkv", "anime-h265")
	if err := e.req.Folders.check(e.req.Source); err != nil {
		t.Fatal(err)
	}
	j, err := openJob(e.req.Folders, e.req.Source, "")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := j.stage(ctx, e.src(), &state{}, 0o644); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	j.close()
	e.untouched()
}
