package convert

import (
	"os"
	"strings"
	"testing"
)

// That a preview matches the conversion is checked in mustConvert.
func TestPreview(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, action, reason string
		prepare              func(e *env)
	}{
		{"normal file", PreviewConvert, "", func(*env) {}},
		{"empty file", PreviewRefuse, "file is empty", func(e *env) { e.write(e.src(), nil) }},
		{"not a video", PreviewRefuse, "", func(e *env) { e.write(e.src(), []byte("hello")) }},
		{"the output exists", PreviewRefuse, "already exists", func(e *env) { e.write(e.out("ep.mkv"), []byte("precious")) }},
		{"removed since the scan", PreviewRefuse, "no longer exists", func(e *env) { must(os.Remove(e.src())) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t, animeClip, "ep.mkv", "anime-h265")
			e.fakeFFmpeg(`exit 1`) // must not encode
			tc.prepare(e)
			before := files(t, e.req.Folders.Input)
			out := files(t, e.req.Folders.Output)
			p, err := e.conv.Preview(t.Context(), e.req)
			if err != nil {
				t.Fatal(err)
			}
			if p.Action != tc.action || !strings.Contains(p.Reason, tc.reason) {
				t.Errorf("%+v", p)
			}
			if tc.action == PreviewConvert && (p.SourceVideo == "" || p.OutputVideo == "" || len(p.Dropped) == 0) {
				t.Errorf("incomplete: %+v", p)
			}
			if len(files(t, e.req.Folders.Input)) != len(before) || len(files(t, e.req.Folders.Output)) != len(out) {
				t.Error("files were changed")
			}
			// The share is read-only in the pod, so not even folders may be created.
			for _, d := range []string{e.req.Folders.Staging, e.req.Folders.Trash} {
				if _, err := os.Stat(d); err == nil {
					t.Errorf("created %s", d)
				}
			}
		})
	}

	// A share that is not reachable says nothing about the file.
	e := newEnv(t, animeClip, "ep.mkv", "anime-h265")
	e.conv.FFprobe = "/nonexistent"
	if p, err := e.conv.Preview(t.Context(), e.req); err == nil {
		t.Errorf("a problem that may pass was reported as final: %+v", p)
	}
}
