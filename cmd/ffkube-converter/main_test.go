package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/Toastyice/ffkube/internal/convert"
)

// Kubernetes decides by the exit code whether a file is tried again.
func TestExitCodes(t *testing.T) {
	const prof = "../../profiles/anime-h265.yaml"
	dir := t.TempDir()
	in := filepath.Join(dir, "in")
	if err := os.Mkdir(in, 0o755); err != nil {
		t.Fatal(err)
	}
	empty := filepath.Join(in, "empty.mkv")
	if err := os.WriteFile(empty, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	folders := []string{"--profile", prof, "--input", in, "--output", dir + "/out", "--staging", dir + "/staging", "--trash", dir + "/trash"}
	for _, tc := range []struct {
		name string
		args []string
		want int
	}{
		{"help", []string{"--help"}, 0},
		{"nothing", nil, convert.ExitUsage},
		{"unknown flag", []string{"--no-such-flag"}, convert.ExitUsage},
		{"no source", folders, convert.ExitUsage},
		{"missing profile", []string{"--profile", dir + "/none.yaml", empty}, convert.ExitUsage},
		{"no folders", []string{"--profile", prof, empty}, convert.ExitUsage},
		{"negative threads", append([]string{"--threads=-1"}, append(folders, empty)...), convert.ExitUsage},
		{"source outside of the input folder", append(folders, dir+"/other.mkv"), convert.ExitUsage},
		{"empty file", append(folders, empty), convert.ExitPermanent},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := run(tc.args); got != tc.want {
				t.Errorf("got %d, want %d", got, tc.want)
			}
		})
	}
}
