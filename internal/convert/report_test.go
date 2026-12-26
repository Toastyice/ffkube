package convert

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestReportAlwaysFits(t *testing.T) {
	long := strings.Repeat("\x01\"", 5000) // grows when escaped
	for _, r := range []Report{
		{Error: long, Permanent: true},
		{Result: &Result{Output: "a", Warnings: slices.Repeat([]string{long[:900]}, 20), Dropped: []string{long}}},
		{Preview: &Preview{Reason: long, Dropped: slices.Repeat([]string{long[:300]}, 40), Warnings: []string{long}}},
		// Linux allows paths of 4096 bytes.
		{Result: &Result{Action: "converted", OutputBytes: 7, Source: long[:4000], Output: long[:4000], Trash: long[:4000]}},
		{Preview: &Preview{Action: PreviewConvert, Output: long[:4000]}},
	} {
		data, err := r.encode()
		if err != nil || len(data) > maxReport {
			t.Fatalf("%d bytes, %v", len(data), err)
		}
		var back Report
		if err := json.Unmarshal(data, &back); err != nil || back.Permanent != r.Permanent {
			t.Error(err)
		}
		if r.Result != nil && (back.Result == nil || back.Result.Action != r.Result.Action || back.Result.OutputBytes != r.Result.OutputBytes) {
			t.Errorf("the result is lost: %s", data)
		}
		if r.Preview != nil && (back.Preview == nil || back.Preview.Action != r.Preview.Action) {
			t.Errorf("the preview is lost: %s", data)
		}
	}
}

// The operator knows the source, but not where the result and the original are.
func TestLongReportKeepsPaths(t *testing.T) {
	path := strings.Repeat("x", 1400)
	data, err := Report{Result: &Result{Source: path, Output: path, Trash: path}}.encode()
	var back Report
	if err != nil || json.Unmarshal(data, &back) != nil || back.Result.Output != path || back.Result.Trash != path {
		t.Errorf("%v: %s", err, data)
	}
}

func TestPruneTrash(t *testing.T) {
	dir := t.TempDir()
	for _, n := range []string{"2026-12-01", "2026-12-17", "2026-12-18", "2026-12-25", "notes", "2026-12"} {
		must(os.MkdirAll(filepath.Join(dir, n, "sub"), 0o755))
	}
	must(os.WriteFile(filepath.Join(dir, "2026-01-01"), nil, 0o644)) // a file, not a day folder
	now := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	removed, err := PruneTrash(dir, 7*24*time.Hour, now)
	if err != nil || !slices.Equal(removed, []string{"2026-12-01", "2026-12-17"}) {
		t.Errorf("%v %v", removed, err)
	}
	if left, _ := os.ReadDir(dir); len(left) != 5 {
		t.Errorf("left: %v", left)
	}
}
