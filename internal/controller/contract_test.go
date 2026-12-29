package controller

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/Toastyice/ffkube/api/v1alpha1"
	"github.com/Toastyice/ffkube/internal/convert"
	"github.com/Toastyice/ffkube/internal/profile"
)

// The Job's arguments and exit codes are plain strings and numbers to the
// compiler. This runs the real converter with them. An empty source fails
// only after flags, profile, folders, size and time were accepted.
func TestConverterAcceptsTheJob(t *testing.T) {
	for _, mode := range []v1alpha1.LibraryMode{v1alpha1.ModeConvert, v1alpha1.ModeReport} {
		t.Run(string(mode), func(t *testing.T) { converterAcceptsTheJob(t, mode, "") })
	}
	t.Run("Hold", func(t *testing.T) { converterAcceptsTheJob(t, v1alpha1.ModeConvert, v1alpha1.PublishFolder) })
}

// The folder Job names a file that nobody converted, and must say so under the right key.
func TestConverterAcceptsTheFolderJob(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "in"), 0o755); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(root, "ffkube-converter")
	if out, err := exec.Command("go", "build", "-o", bin, "github.com/Toastyice/ffkube/cmd/ffkube-converter").CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	source := "-show/cost $(HOME), ep 1.mkv"
	job, err := newFolderJob(&Options{}, &v1alpha1.MediaLibrary{Spec: v1alpha1.MediaLibrarySpec{
		InputPath: "in", OutputPath: "out", StagingPath: "staging", Trash: v1alpha1.TrashSpec{Path: "trash"},
	}}, []*v1alpha1.Transcode{{Spec: v1alpha1.TranscodeSpec{Source: source}}})
	if err != nil {
		t.Fatal(err)
	}
	report := filepath.Join(root, "report")
	inPod := strings.NewReplacer("$$", "$", mediaMount+"/", root+"/", "/dev/termination-log", report)
	cmd := exec.Command(bin)
	for _, a := range job.Spec.Template.Spec.Containers[0].Args {
		cmd.Args = append(cmd.Args, inPod.Replace(a))
	}
	out, err := cmd.CombinedOutput()
	data, _ := os.ReadFile(report)
	var got convert.Report
	if json.Unmarshal(data, &got) != nil || err != nil || got.Folder == nil || got.Folder.Failed[convert.FileKey(source)] == "" {
		t.Errorf("%v, report %q, output:\n%s", err, data, out)
	}
}

func converterAcceptsTheJob(t *testing.T, mode v1alpha1.LibraryMode, publish v1alpha1.PublishMode) {
	root := t.TempDir()
	bin := filepath.Join(root, "ffkube-converter")
	if out, err := exec.Command("go", "build", "-o", bin, "github.com/Toastyice/ffkube/cmd/ffkube-converter").CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	source := filepath.Join(root, "in", "show", "cost $(HOME).mkv")
	if err := os.MkdirAll(filepath.Dir(source), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(source, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(source)
	if err != nil {
		t.Fatal(err)
	}
	prof, err := profile.Load("../../profiles/anime-h265.yaml")
	if err != nil {
		t.Fatal(err)
	}
	lib := &v1alpha1.MediaLibrary{Spec: v1alpha1.MediaLibrarySpec{
		Mode: mode, Publish: publish, InputPath: "in", OutputPath: "out", StagingPath: "staging",
		Trash: v1alpha1.TrashSpec{Path: "trash", Retention: metav1.Duration{Duration: time.Hour}},
	}}
	job, err := newJob(&Options{}, &v1alpha1.Transcode{Spec: v1alpha1.TranscodeSpec{
		Source: "show/" + filepath.Base(source), SourceModTime: metav1.NewTime(st.ModTime()),
	}}, lib, prof)
	if err != nil {
		t.Fatal(err)
	}

	if hold := slices.Contains(job.Spec.Template.Spec.Containers[0].Args, "--hold"); hold != (publish == v1alpha1.PublishFolder) {
		t.Errorf("--hold: %v", hold)
	}
	report := filepath.Join(root, "report")
	c := job.Spec.Template.Spec.Containers[0]
	inPod := strings.NewReplacer("$$", "$", mediaMount+"/", root+"/", "="+scratchMount, "="+root,
		"/dev/termination-log", report, "=:8080", "=127.0.0.1:0")
	cmd := exec.Command(bin)
	for _, a := range c.Args {
		cmd.Args = append(cmd.Args, inPod.Replace(a))
	}
	for _, e := range c.Env {
		cmd.Env = append(cmd.Env, e.Name+"="+inPod.Replace(e.Value))
	}
	out, err := cmd.CombinedOutput()

	data, _ := os.ReadFile(report)
	var got convert.Report
	if mode == v1alpha1.ModeReport {
		if json.Unmarshal(data, &got) != nil || err != nil || got.Preview == nil || !strings.Contains(got.Preview.Reason, "file is empty") {
			t.Errorf("%v, report %q, output:\n%s", err, data, out)
		}
		if !c.VolumeMounts[0].ReadOnly {
			t.Error("a report could write to the share")
		}
		return
	}
	if json.Unmarshal(data, &got) != nil || !strings.Contains(got.Error, "file is empty") {
		t.Errorf("report %q, output:\n%s", data, out)
	}
	var exit *exec.ExitError
	noRetry := job.Spec.PodFailurePolicy.Rules[0].OnExitCodes.Values
	if !errors.As(err, &exit) || !slices.Contains(noRetry, int32(exit.ExitCode())) {
		t.Errorf("a file that can never work must not be retried: %v, want one of %v", err, noRetry)
	}
	if err := exec.Command(bin, "--no-such-flag").Run(); !errors.As(err, &exit) || !slices.Contains(noRetry, int32(exit.ExitCode())) {
		t.Errorf("wrong flags must not be retried: %v, want one of %v", err, noRetry)
	}
	if slices.Contains(noRetry, 2) {
		t.Error("Go ends with 2 after a crash, which says nothing about the file")
	}
}
