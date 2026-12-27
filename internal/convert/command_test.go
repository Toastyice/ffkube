package convert

import (
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

type commandEnv struct {
	*testing.T
	conv *Converter
	cmd  Command
}

func newCommand(t *testing.T, args ...string) *commandEnv {
	t.Helper()
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "scratch"), 0o755); err != nil {
		t.Fatal(err)
	}
	return &commandEnv{t, &Converter{FFmpeg: "ffmpeg", Log: slog.New(slog.NewTextHandler(t.Output(), nil))}, Command{
		Args: args, Inputs: map[string]string{"file.mkv": animeClip}, ID: "one",
		Scratch: filepath.Join(dir, "scratch"), Output: filepath.Join(dir, "share/out"), Staging: filepath.Join(dir, "share/.staging"),
	}}
}

func (e *commandEnv) input() string { return filepath.Join(InputDir(e.cmd.Scratch), "file.mkv") }

func (e *commandEnv) both() (*Result, error) {
	e.Helper()
	if err := e.conv.Run(e.Context(), e.cmd); err != nil {
		return nil, err
	}
	return e.conv.Publish(e.Context(), e.cmd)
}

func (e *commandEnv) want(names ...string) {
	e.Helper()
	if got := files(e.T, e.cmd.Output); !slices.Equal(got, names) {
		e.Errorf("the output has %q, want %q", got, names)
	}
}

func TestCommand(t *testing.T) {
	t.Parallel()
	e := newCommand(t)
	e.cmd.Args = []string{"-i", e.input(), "-map", "0:v", "-t", "2", "-r", "2", "-c:v", "png", "still-%d.png", "-map", "0:a:0", "-c", "copy", "sound.mka"}
	res, err := e.both()
	if err != nil {
		t.Fatal(err)
	}
	e.want("sound.mka", "still-1.png", "still-2.png", "still-3.png", "still-4.png")
	if res.Output != "sound.mka and 4 more" || res.OutputBytes == 0 || res.Action != "created" || len(res.Warnings) != 0 || res.Seconds <= 0 {
		t.Errorf("%+v", res)
	}
	if left := files(t, e.cmd.Staging); len(left) != 1 || filepath.Base(left[0]) != "state.json" {
		t.Errorf("staging has %q", left)
	}

	// Kubernetes may repeat a pod after its success. Its scratch folder is new.
	if err := os.Remove(filepath.Join(e.cmd.Output, "sound.mka")); err != nil {
		t.Fatal(err)
	}
	e.conv.FFmpeg = "/no/such/program"
	if err := os.RemoveAll(e.cmd.Scratch); err != nil {
		t.Fatal(err)
	}
	if res, err = e.both(); err != nil || res.Action != "resumed" || res.Output != "sound.mka and 4 more" {
		t.Errorf("%+v, %v", res, err)
	}
	e.want("still-1.png", "still-2.png", "still-3.png", "still-4.png")
}

func TestCommandFails(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		args  []string // INPUT is the input
		limit int64
		want  error
		text  string
	}{
		"wrong option":     {[]string{"-i", "INPUT", "-no-such-option", "1", "x.mkv"}, 0, ErrCommand, "no-such-option"},
		"no result":        {[]string{"-i", "INPUT", "-f", "null", "-"}, 0, ErrCommand, "wrote no file"},
		"empty result":     {[]string{"-i", "INPUT", "-map", "0:v", "-c", "copy", "-f", "data", "-fs", "0", "x", "-t", "1", "ok.mkv"}, 0, ErrCommand, "x is empty"},
		"one large file":   {[]string{"-i", "INPUT", "-map", "0:v", "-c:v", "rawvideo", "x.nut"}, 1 << 20, ErrTooLarge, "raise resources.scratch"},
		"many small files": {[]string{"-i", "INPUT", "-map", "0:v", "-c:v", "bmp", "x%d.bmp"}, 1 << 20, ErrTooLarge, "raise resources.scratch"},
		"endless":          {[]string{"-stream_loop", "-1", "-i", "INPUT", "-map", "0:v", "-c:v", "bmp", "x%d.bmp"}, 50 << 20, ErrTooLarge, "raise resources.scratch"},
		"name is taken":    {[]string{"-i", "INPUT", "-c", "copy", "taken.mkv"}, 0, ErrExists, "taken.mkv"},
		"one name taken":   {[]string{"-i", "INPUT", "-map", "0:v", "-frames:v", "3", "-c:v", "png", "taken%d.png"}, 0, ErrExists, "taken2.png"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newCommand(t)
			e.conv.ScratchLimit = tc.limit
			for _, a := range tc.args {
				e.cmd.Args = append(e.cmd.Args, strings.ReplaceAll(a, "INPUT", e.input()))
			}
			if err := os.MkdirAll(e.cmd.Output, 0o755); err != nil {
				t.Fatal(err)
			}
			for _, f := range []string{"taken.mkv", "taken2.png"} {
				if err := os.WriteFile(filepath.Join(e.cmd.Output, f), []byte("mine"), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			_, err := e.both()
			if !errors.Is(err, tc.want) || !Permanent(err) || !strings.Contains(err.Error(), tc.text) {
				t.Errorf("got %v", err)
			}
			e.want("taken.mkv", "taken2.png")
			for _, f := range []string{"taken.mkv", "taken2.png"} {
				if data, _ := os.ReadFile(filepath.Join(e.cmd.Output, f)); string(data) != "mine" {
					t.Errorf("%s was changed", f)
				}
			}
			for _, f := range files(t, filepath.Dir(e.cmd.Staging)) {
				if strings.HasPrefix(f, ".staging") {
					t.Errorf("left %s", f)
				}
			}
			if _, err := os.Stat(filepath.Join(e.cmd.Scratch, "out", "taken.mkv")); name == "name is taken" && err == nil {
				t.Error("it noticed only after the work")
			}
		})
	}
}

// ffmpeg ends normally if the share fails while it reads. That is worth another try.
func TestCommandCutShort(t *testing.T) {
	t.Parallel()
	e := newCommand(t, "x.mkv")
	e.conv.FFmpeg = filepath.Join(t.TempDir(), "ffmpeg")
	script := "#!/bin/sh\necho half > x.mkv\necho '[in#0 @ 0x1] Error during demuxing: Input/output error' >&2\n"
	if err := os.WriteFile(e.conv.FFmpeg, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := e.conv.Run(t.Context(), e.cmd); err == nil || Permanent(err) {
		t.Errorf("got %v", err)
	}
	// Killed, most likely because of its memory.
	if err := os.WriteFile(e.conv.FFmpeg, []byte("#!/bin/sh\nkill -9 $$\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := e.conv.Run(t.Context(), e.cmd); err == nil || Permanent(err) || !strings.Contains(err.Error(), "limits.memory") {
		t.Errorf("got %v", err)
	}
}

// ffmpeg must not make Publish read a file that it could not read itself.
func TestPublishFollowsNoLink(t *testing.T) {
	t.Parallel()
	e := newCommand(t)
	e.cmd.Args = []string{"-i", e.input(), "-c", "copy", "x.mkv"}
	if err := e.conv.Run(t.Context(), e.cmd); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/etc/passwd", filepath.Join(e.cmd.Scratch, "out", "y")); err != nil {
		t.Fatal(err)
	}
	if _, err := e.conv.Publish(t.Context(), e.cmd); !errors.Is(err, ErrCommand) {
		t.Errorf("got %v", err)
	}
	e.want()
}

// The pod can stop at any point of Publish.
func TestPublishGoesOn(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		stop func(e *commandEnv, j *job, st *commandState)
		want []string
		err  error
	}{
		"while copying":     {func(e *commandEnv, j *job, _ *commandState) { must(os.Remove(j.stateFile())) }, []string{"a.mkv", "b.mkv"}, nil},
		"before publishing": {func(*commandEnv, *job, *commandState) {}, []string{"a.mkv", "b.mkv"}, nil},
		"a backup tool added a name": {func(e *commandEnv, j *job, _ *commandState) {
			must(os.Link(j.stagedFile("a.mkv"), filepath.Join(e.cmd.Staging, "backup")))
		}, []string{"a.mkv", "b.mkv"}, nil},
		"a backup tool added a name, and stopped before the first": {func(e *commandEnv, j *job, st *commandState) {
			must(os.Link(j.stagedFile("a.mkv"), filepath.Join(e.cmd.Staging, "backup")))
			st.Publishing, st.Files[0].Links, st.Files[1].Links = true, 2, 1
			must(j.save(st))
		}, []string{"a.mkv", "b.mkv"}, nil},
		"after the first": {func(e *commandEnv, j *job, st *commandState) {
			st.Publishing, st.Files[0].Links, st.Files[1].Links = true, 1, 1
			must(j.save(st))
			must(os.Link(j.stagedFile("a.mkv"), filepath.Join(e.cmd.Output, "a.mkv")))
		}, []string{"a.mkv", "b.mkv"}, nil},
		"after the first, and a backup tool removed its name": {func(e *commandEnv, j *job, st *commandState) {
			st.Publishing, st.Files[0].Links, st.Files[1].Links = true, 2, 1
			must(j.save(st))
			must(os.Link(j.stagedFile("a.mkv"), filepath.Join(e.cmd.Output, "a.mkv")))
		}, []string{"a.mkv", "b.mkv"}, nil},
		"after the first, which was moved": {func(e *commandEnv, j *job, st *commandState) {
			st.Publishing, st.Files[0].Links, st.Files[1].Links = true, 1, 1
			must(j.save(st))
			must(os.Link(j.stagedFile("a.mkv"), filepath.Join(e.cmd.Output, "moved.mkv")))
		}, []string{"b.mkv", "moved.mkv"}, nil},
		"another file took the name": {func(e *commandEnv, _ *job, _ *commandState) {
			must(os.WriteFile(filepath.Join(e.cmd.Output, "b.mkv"), []byte("mine"), 0o600))
		}, []string{"b.mkv"}, ErrExists},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newCommand(t)
			e.cmd.Args = []string{"-i", e.input(), "-c", "copy", "a.mkv", "-c", "copy", "b.mkv"}
			must(e.conv.Run(t.Context(), e.cmd))
			must(sameDisk(e.cmd.Output, e.cmd.Staging))
			j, err := openJob(Folders{Output: e.cmd.Output, Staging: e.cmd.Staging}, ".", e.cmd.ID)
			must(err)
			var st commandState
			must(j.stageCommand(t.Context(), e.cmd, &st))
			tc.stop(e, j, &st)
			j.close()
			if _, err := e.conv.Publish(t.Context(), e.cmd); !errors.Is(err, tc.err) {
				t.Errorf("got %v, want %v", err, tc.err)
			}
			e.want(tc.want...)
			var after commandState
			data, err := os.ReadFile(j.stateFile())
			must(err)
			must(json.Unmarshal(data, &after))
			if after.Done != (tc.err == nil) {
				t.Errorf("done: %v", after.Done)
			}
		})
	}
}
