package convert

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func (e *env) publishFolder(sources ...string) (*FolderResult, error) {
	return e.conv.PublishFolder(e.Context(), e.req.Folders, sources)
}

func TestHold(t *testing.T) {
	t.Parallel()
	for name, clip := range map[string]string{"converted": animeClip, "moved": hevcClip} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t, clip, "s/ep.mkv", "anime-h265")
			if clip == hevcClip {
				must(e.moveAll())
			}
			e.req.Hold = true
			waits := func(r *Result, action string) {
				t.Helper()
				if r.Action != action || !r.Held || r.OutputBytes == 0 {
					t.Errorf("%+v", r)
				}
				if _, err := os.Stat(e.src()); err != nil {
					t.Errorf("the original has moved: %v", err)
				}
				if f := slices.Concat(files(t, e.req.Folders.Output), files(t, e.req.Folders.Trash)); len(f) > 0 {
					t.Errorf("too early: %v", f)
				}
			}
			waits(e.mustConvert(), name)
			waits(e.mustConvert(), "resumed") // the pod was stopped before it could report

			for range 2 { // the second time, there is nothing left to do
				if r, err := e.publishFolder("s/ep.mkv"); err != nil || len(r.Failed) > 0 {
					t.Fatal(r, err)
				}
			}
			if name == "converted" {
				e.published("s/ep.mkv")
			} else if f := files(t, e.req.Folders.Output); !slices.Equal(f, []string{"s/ep.mkv"}) {
				t.Error(f)
			}
			if r := e.mustConvert(); r.Held || r.Action != "resumed" {
				t.Errorf("published, but %+v", r)
			}
		})
	}
}

// heldFolder has three files that are staged, with their names as content.
func heldFolder(t *testing.T) *env {
	e := newEnv(t, hevcClip, "s/1.mkv", "anime-h265")
	e.fakeFFmpeg("exit 1") // nothing may be encoded again
	for _, source := range []string{"s/1.mkv", "s/2.mkv", "s/3.mkv"} {
		e.write(filepath.Join(e.req.Folders.Input, source), []byte("original "+source))
		must(e.req.Folders.check(source))
		j, err := openJob(e.req.Folders, source, "")
		must(err)
		fi, err := os.Stat(filepath.Join(e.req.Folders.Input, source))
		must(err)
		tmp := filepath.Join(e.req.Scratch, "x")
		e.write(tmp, []byte(source))
		must(j.stage(t.Context(), tmp, &state{Source: source, Output: source, SourceBytes: fi.Size(), SourceModTime: fi.ModTime()}, 0o644))
		j.close()
	}
	return e
}

func TestPublishFolder(t *testing.T) {
	t.Parallel()
	all := []string{"s/1.mkv", "s/2.mkv", "s/3.mkv"}
	// step does something with the job of one file, as if a run had stopped there.
	step := func(e *env, source string, f func(*job, *state)) {
		j, err := openJob(e.req.Folders, source, "")
		must(err)
		defer j.close()
		st, err := j.load(Request{})
		must(err)
		f(j, st)
	}
	prepare := func(j *job, st *state) { _, err := j.prepare(st); must(err) }
	for _, tc := range []struct {
		name   string
		before func(e *env)
		failed string // the file that cannot be published
	}{
		{name: "from the start", before: func(*env) {}},
		{name: "stopped after moving one original", before: func(e *env) { step(e, "s/2.mkv", prepare) }},
		{name: "stopped after publishing one", before: func(e *env) {
			for _, s := range all {
				step(e, s, prepare)
			}
			step(e, "s/1.mkv", func(j *job, st *state) { must(j.link(st)) })
		}},
		{name: "stopped after completing one", before: func(e *env) { step(e, "s/3.mkv", func(j *job, st *state) { must(j.finish(st)) }) }},
		{name: "a name is taken", failed: "s/2.mkv", before: func(e *env) { e.write(e.out("s/2.mkv"), []byte("in the way")) }},
		{name: "two get the same name", failed: "s/3.mkv", before: func(e *env) {
			step(e, "s/3.mkv", func(j *job, st *state) { st.Output = "s/1.mkv"; must(j.save(st)) })
		}},
		{name: "a result is gone", failed: "s/2.mkv", before: func(e *env) { step(e, "s/2.mkv", func(j *job, _ *state) { must(os.RemoveAll(j.dir)) }) }},
		{name: "a result is damaged", failed: "s/1.mkv", before: func(e *env) { step(e, "s/1.mkv", func(j *job, _ *state) { must(os.Truncate(j.staged(), 1)) }) }},
		{name: "an original was replaced", failed: "s/1.mkv", before: func(e *env) { e.write(e.src(), []byte("a newer version")) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			e := heldFolder(t)
			tc.before(e)
			r, err := e.publishFolder(all...)
			if err != nil {
				t.Fatal(err)
			}
			for _, source := range all {
				original := filepath.Join(e.req.Folders.Input, source)
				if source == tc.failed {
					if r.Failed[FileKey(source)] == "" {
						t.Errorf("%s: no reason in %v", source, r.Failed)
					}
					if _, err := os.Stat(original); err != nil {
						t.Errorf("%s failed, and the original is gone: %v", source, err)
					}
					continue
				}
				if data, _ := os.ReadFile(e.out(source)); string(data) != source {
					t.Errorf("%s has %q", source, data)
				}
				if _, err := os.Stat(original); !errors.Is(err, fs.ErrNotExist) {
					t.Errorf("%s is still in the input folder: %v", source, err)
				}
			}
			want := 0
			if tc.failed != "" {
				want = 1
			}
			if len(r.Failed) != want {
				t.Errorf("failed: %v", r.Failed)
			}
			if f := files(t, e.req.Folders.Trash); len(f) != len(all)-want {
				t.Errorf("trash has %v", f)
			}
		})
	}
}

// The place in staging is needed for the newer version, so the older one cannot wait there.
func TestHoldKeepsTheOnlyCopy(t *testing.T) {
	t.Parallel()
	e := heldFolder(t)
	e.req.Hold = true
	j, err := openJob(e.req.Folders, "s/1.mkv", "")
	must(err)
	st, err := j.load(Request{})
	must(err)
	must(j.trash(e.src(), st))
	j.close()
	e.write(e.src(), []byte("newer, and broken"))
	if _, err := e.convert(); err == nil {
		t.Error("the broken newer file was accepted")
	}
	if got, _ := os.ReadFile(e.out("s/1.mkv")); string(got) != "s/1.mkv" {
		t.Error("the result of the old version was lost")
	}
}

// A file that is missing in the report would count as published.
func TestFolderReportKeepsEveryFailure(t *testing.T) {
	r := FolderResult{Failed: map[string]string{}}
	for i := range 100 {
		r.Failed[FileKey(strings.Repeat("x", i+1))] = strings.Repeat("a long reason ", 50)
	}
	data, err := Report{Folder: &r}.encode()
	if err != nil || len(data) > maxReport || strings.Count(string(data), ":") < 100 {
		t.Errorf("%v, %d bytes: %.200s", err, len(data), data)
	}
}
