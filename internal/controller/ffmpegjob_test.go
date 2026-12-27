package controller

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/events"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/metrics"

	"github.com/Toastyice/ffkube/api/v1alpha1"
	"github.com/Toastyice/ffkube/internal/convert"
	"github.com/Toastyice/ffkube/internal/profile"
)

func fileInput(path string) map[string]v1alpha1.SharePath {
	return map[string]v1alpha1.SharePath{"file": v1alpha1.SharePath(path)}
}

// readyJob is an FFmpegJob whose file was found.
func readyJob(name string) *v1alpha1.FFmpegJob {
	return &v1alpha1.FFmpegJob{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "n", UID: types.UID("uid-" + name)},
		Spec: v1alpha1.FFmpegJobSpec{Inputs: fileInput("in/film.mkv"), OutputPath: "out", StagingPath: ".staging",
			ProfileRef: &v1alpha1.ProfileRef{Name: "p"}},
		Status: v1alpha1.FFmpegJobStatus{TranscodeStatus: v1alpha1.TranscodeStatus{Phase: v1alpha1.PhasePending},
			SourceBytes: 1, SourceModTime: new(metav1.NewTime(time.Unix(1e9, 0)))},
	}
}

func TestCheckFFmpegJob(t *testing.T) {
	lib := v1alpha1.MediaLibrary{ObjectMeta: metav1.ObjectMeta{Name: "lib"}, Spec: v1alpha1.MediaLibrarySpec{
		InputPath: "lib/in", OutputPath: "lib/out", StagingPath: "lib/.staging", Trash: v1alpha1.TrashSpec{Path: "lib/.trash"}}}
	for _, tc := range []struct {
		name   string
		change func(*v1alpha1.FFmpegJobSpec)
		want   string // empty means that it is fine
	}{
		{"own folders", func(*v1alpha1.FFmpegJobSpec) {}, ""},
		{"next to the input", func(s *v1alpha1.FFmpegJobSpec) { s.OutputPath = "in" }, ""},
		{"file at the top", func(s *v1alpha1.FFmpegJobSpec) { s.Inputs = fileInput("film.mkv") }, ""},
		{"into the output of a library", func(s *v1alpha1.FFmpegJobSpec) { s.OutputPath = "lib/out" }, ""},
		{"above a library", func(s *v1alpha1.FFmpegJobSpec) { s.OutputPath = "lib" }, ""},
		{"staging of a library", func(s *v1alpha1.FFmpegJobSpec) { s.StagingPath = "lib/.staging/" }, ""},
		{"trash on another share", func(s *v1alpha1.FFmpegJobSpec) { s.OutputPath, s.Claim = "lib/.trash", "nas2" }, ""},

		{"input outside", func(s *v1alpha1.FFmpegJobSpec) { s.Inputs = fileInput("../film.mkv") }, "inputs.file"},
		{"absolute input", func(s *v1alpha1.FFmpegJobSpec) { s.Inputs = fileInput("/etc/passwd") }, "inputs.file"},
		{"output outside", func(s *v1alpha1.FFmpegJobSpec) { s.OutputPath = "a/../../b" }, "outputPath"},
		{"the whole share", func(s *v1alpha1.FFmpegJobSpec) { s.OutputPath = "./" }, "outputPath"},
		{"staging in the output", func(s *v1alpha1.FFmpegJobSpec) { s.StagingPath = "out/x" }, "overlap"},
		{"into a trash", func(s *v1alpha1.FFmpegJobSpec) { s.OutputPath = "lib/.trash/2026-01-01" }, "trash.path of library lib"},
		{"into a staging folder", func(s *v1alpha1.FFmpegJobSpec) { s.OutputPath = "lib/.staging" }, "stagingPath of library lib"},
		{"staging in a library's input", func(s *v1alpha1.FFmpegJobSpec) { s.StagingPath = "lib/in/x" }, "inputPath of library lib"},
	} {
		j := readyJob("x")
		tc.change(&j.Spec)
		err := checkFFmpegJob(j, []v1alpha1.MediaLibrary{lib})
		if tc.want == "" && err != nil || tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)) {
			t.Errorf("%s: got %v, want %q", tc.name, err, tc.want)
		}
	}
}

func TestFindFile(t *testing.T) {
	outside, root := t.TempDir(), t.TempDir()
	for name, content := range map[string]string{outside + "/secret": "x", root + "/film.mkv": "four", root + "/empty.mkv": ""} {
		if err := os.WriteFile(name, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for link, to := range map[string]string{"link.mkv": outside + "/secret", "folder": outside} {
		if err := os.Symlink(to, filepath.Join(root, link)); err != nil {
			t.Fatal(err)
		}
	}
	for name, want := range map[string]string{
		"film.mkv": "", "./film.mkv": "", "no.mkv": "does not exist", "empty.mkv": "is empty", ".": "not a regular file",
		"link.mkv": "not a regular file", "folder/secret": "escapes",
	} {
		file, problem, err := findFile(t.Context(), &shareScan{}, root, name)
		if err != nil || (want == "") != (problem == "") || !strings.Contains(problem, want) {
			t.Errorf("%s: %q, %v; want %q", name, problem, err, want)
		}
		if want == "" && file.Size != 4 {
			t.Errorf("%s: %+v", name, file)
		}
	}
}

func TestFFmpegJobGoesFirst(t *testing.T) {
	q, _ := queueWith(t, nil) // two free workers, three files of libraries
	change := func(name string, f func(*v1alpha1.FFmpegJob)) *v1alpha1.FFmpegJob {
		j := readyJob(name)
		f(j)
		return j
	}
	for _, j := range []*v1alpha1.FFmpegJob{
		readyJob("ready"),
		change("a-suspended", func(j *v1alpha1.FFmpegJob) { j.Spec.Suspend = true }),
		change("a-file-missing", func(j *v1alpha1.FFmpegJob) { j.Status.SourceModTime = nil }),
		change("a-done", func(j *v1alpha1.FFmpegJob) { j.Status.Phase = v1alpha1.PhaseSucceeded }),
		change("a-no-profile", func(j *v1alpha1.FFmpegJob) { j.Spec.ProfileRef.Name = "other" }),
		change("a-no-claim", func(j *v1alpha1.FFmpegJob) { j.Spec.Claim = "other" }),
		change("a-too-large", func(j *v1alpha1.FFmpegJob) { j.Status.SourceBytes = 1 << 50 }),
	} {
		if err := q.Create(t.Context(), j); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := q.Reconcile(t.Context(), ctrl.Request{}); err != nil {
		t.Fatal(err)
	}
	// The other worker went to a-bad, whose Job queueWith does not store.
	if got := jobNames(t, q.Client); got != "ffmpegjob-ready" {
		t.Errorf("Jobs %q", got)
	}
	for phase, want := range map[string]float64{"Pending": 6, "Succeeded": 1, "Failed": 0} {
		if got := metricValue(t, "ffkube_ffmpegjobs", map[string]string{"phase": phase}); got != want {
			t.Errorf("the metric has %v %s, want %v", got, phase, want)
		}
	}
}

func TestRefusedFFmpegJobDoesNotStopTheQueue(t *testing.T) {
	q, _ := queueWith(t, nil)
	if err := q.Create(t.Context(), readyJob("x")); err != nil {
		t.Fatal(err)
	}
	q.Client = interceptor.NewClient(q.Client.(client.WithWatch), interceptor.Funcs{
		Create: func(ctx context.Context, c client.WithWatch, o client.Object, opts ...client.CreateOption) error {
			if o.GetName() == "ffmpegjob-x" || o.GetName() == "a-bad" {
				return errQuota
			}
			return c.Create(ctx, o, opts...)
		},
	})
	if _, err := q.Reconcile(t.Context(), ctrl.Request{}); err != nil {
		t.Fatal(err)
	}
	if got := jobNames(t, q.Client); got != "b-other" {
		t.Errorf("Jobs %q", got)
	}
	if m := q.Refused.reason("uid-x"); !strings.Contains(m, "exceeded quota") {
		t.Errorf("noted %q", m)
	}
}

// See TestConverterAcceptsTheJob.
func TestConverterAcceptsTheFFmpegJob(t *testing.T) {
	root := t.TempDir()
	bin := filepath.Join(root, "ffkube-converter")
	if out, err := exec.Command("go", "build", "-o", bin, "github.com/Toastyice/ffkube/cmd/ffkube-converter").CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	share := filepath.Join(root, "share")
	source := filepath.Join(share, "in", "cost $(HOME).mkv")
	if err := os.MkdirAll(filepath.Dir(source), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(source, nil, 0o644); err != nil { // fails after all options were accepted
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
	j := readyJob("x")
	j.Spec.Inputs, j.Status.SourceBytes, j.Status.SourceModTime = fileInput("in/"+filepath.Base(source)), 0, new(metav1.NewTime(st.ModTime()))
	job, err := newFFmpegJob(&Options{}, j, prof)
	if err != nil {
		t.Fatal(err)
	}
	c := job.Spec.Template.Spec.Containers[0]
	for _, m := range c.VolumeMounts {
		if m.MountPath == inputMount && !m.ReadOnly {
			t.Error("the input can be written to")
		}
	}
	report := filepath.Join(root, "report")
	inPod := strings.NewReplacer("$$", "$", mediaMount+"/", share+"/", inputMount+"/", share+"/", "="+scratchMount, "="+root,
		"/dev/termination-log", report, "=:8080", "=127.0.0.1:0")
	cmd := exec.Command(bin)
	for _, a := range c.Args {
		if strings.HasPrefix(a, "--input=") && !strings.HasPrefix(a, "--input="+inputMount+"/") {
			t.Errorf("%s does not use the read-only mount", a)
		}
		cmd.Args = append(cmd.Args, inPod.Replace(a))
	}
	if last := c.Args[len(c.Args)-1]; !strings.HasPrefix(last, inputMount+"/") {
		t.Errorf("%s does not use the read-only mount", last)
	}
	for _, e := range c.Env {
		cmd.Env = append(cmd.Env, e.Name+"="+inPod.Replace(e.Value))
	}
	out, _ := cmd.CombinedOutput()
	var got convert.Report
	data, _ := os.ReadFile(report)
	if json.Unmarshal(data, &got) != nil || !strings.Contains(got.Error, "file is empty") {
		t.Errorf("report %q, output:\n%s", data, out)
	}
}

func TestFFmpegJob(t *testing.T) {
	t.Parallel()
	c := startCluster(t, "ffmpegjob")
	c.library("anime", 0) // for its profile
	var profiles v1alpha1.TranscodeProfileList
	c.must(c.List(c.ctx, &profiles, client.InNamespace(c.ns)))

	job := func() *v1alpha1.FFmpegJob {
		return &v1alpha1.FFmpegJob{ObjectMeta: metav1.ObjectMeta{Name: "film", Namespace: c.ns}, Spec: v1alpha1.FFmpegJobSpec{
			Inputs: fileInput("movies/film.mkv"), OutputPath: "converted", ProfileRef: &v1alpha1.ProfileRef{Name: profiles.Items[0].Name}}}
	}
	get := func() *v1alpha1.FFmpegJob {
		var j v1alpha1.FFmpegJob
		c.must(c.Get(c.ctx, client.ObjectKey{Namespace: c.ns, Name: "film"}, &j))
		return &j
	}
	want := func(phase v1alpha1.Phase, message string) *v1alpha1.FFmpegJob {
		t.Helper()
		var j *v1alpha1.FFmpegJob
		c.eventually(fmt.Sprintf("%s with %q", phase, message), func() (bool, string) {
			j = get()
			return j.Status.Phase == phase && strings.Contains(j.Status.Message, message), fmt.Sprintf("%+v", j.Status)
		})
		return j
	}
	change := func(f func(*v1alpha1.FFmpegJob)) error {
		j := get()
		before := j.DeepCopy()
		f(j)
		return c.Patch(c.ctx, j, client.MergeFrom(before))
	}
	pod := func() *corev1.Pod { t.Helper(); return c.podOfJob("film", func() string { return "ffmpegjob-film" }) }

	t.Log("it says that the file is missing")
	c.create(job())
	j := want(v1alpha1.PhasePending, "does not exist")
	if j.Spec.StagingPath == "" {
		t.Error("no default for stagingPath")
	}

	t.Log("it starts once the file is there")
	c.file("movies/film.mkv", time.Hour)
	c.must(change(func(j *v1alpha1.FFmpegJob) { j.Labels = map[string]string{"look": "again"} })) // it would take up to a minute
	pod()
	c.eventually("progress", func() (bool, string) {
		s := get().Status
		return s.Phase == v1alpha1.PhaseRunning && s.ProgressPercent == 42 && s.File == "movies/film.mkv", fmt.Sprintf("%+v", s)
	})

	t.Log("only suspend can be changed")
	if change(func(j *v1alpha1.FFmpegJob) { j.Spec.OutputPath = "other" }) == nil || change(func(j *v1alpha1.FFmpegJob) { j.Spec.Claim = "nas2" }) == nil {
		t.Error("another change was accepted")
	}
	c.must(change(func(j *v1alpha1.FFmpegJob) { j.Spec.Suspend = true }))
	c.eventually("the pod is stopped", func() (bool, string) {
		c.removeTerminating()
		return len(c.pods()) == 0, fmt.Sprint(len(c.pods()), " pods")
	})
	want(v1alpha1.PhaseSuspended, "")

	t.Log("a failure stays until someone wants a retry")
	c.must(change(func(j *v1alpha1.FFmpegJob) { j.Spec.Suspend = false }))
	c.end(pod(), convert.ExitPermanent, convert.Report{Error: "broken film", Permanent: true})
	want(v1alpha1.PhaseFailed, "broken film")
	c.must(change(func(j *v1alpha1.FFmpegJob) { j.Annotations = map[string]string{v1alpha1.RetryAnnotation: "1"} }))
	c.eventually("the failed pod is gone", func() (bool, string) {
		c.removeTerminating()
		s := get().Status
		return s.Phase != v1alpha1.PhaseFailed, fmt.Sprintf("%+v", s)
	})
	p := pod()
	c.end(p, 0, success)
	j = want(v1alpha1.PhaseSucceeded, "")
	if j.Status.Output != "x.mkv" || j.Status.Node == "" || j.Status.SourceBytes == 0 || len(j.Annotations) != 0 {
		t.Errorf("%+v", j)
	}

	t.Log("the same name again is a new conversion")
	c.must(c.Delete(c.ctx, j))
	c.create(job())
	c.eventually("a new pod", func() (bool, string) {
		c.removeTerminating()
		for _, n := range c.pods() {
			if n.Name != p.Name && n.Spec.NodeName != "" {
				return true, ""
			}
		}
		return false, fmt.Sprintf("%+v", get().Status)
	})
	if get().Status.Phase == v1alpha1.PhaseSucceeded {
		t.Error("the new one took the result of the old one")
	}

	t.Log("deleting it stops the conversion")
	c.must(c.Delete(c.ctx, get()))
	c.eventually("nothing is left", func() (bool, string) {
		c.removeTerminating()
		var jobs batchv1.JobList
		c.must(c.List(c.ctx, &jobs, client.InNamespace(c.ns)))
		return len(c.pods()) == 0 && len(jobs.Items) == 0, fmt.Sprint(len(c.pods()), " pods, ", len(jobs.Items), " jobs")
	})
}

// metricValue returns what Prometheus gets, or -1.
func metricValue(t *testing.T, name string, labels map[string]string) float64 {
	t.Helper()
	all, err := metrics.Registry.Gather()
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range all {
		for _, m := range f.Metric {
			got := map[string]string{}
			for _, l := range m.Label {
				got[l.GetName()] = l.GetValue()
			}
			if f.GetName() == name && maps.Equal(got, labels) {
				return m.GetGauge().GetValue() + m.GetCounter().GetValue()
			}
		}
	}
	return -1
}

// The metrics have no name of a job, or each one would leave a time series behind.
func TestFFmpegJobMetrics(t *testing.T) {
	value := func(name string, labels map[string]string) float64 { t.Helper(); return metricValue(t, name, labels) }
	phase := func(p v1alpha1.Phase) map[string]string { return map[string]string{"phase": string(p)} }
	const current, ended = "ffkube_ffmpegjobs", "ffkube_ffmpegjobs_finished_total"
	for _, p := range []v1alpha1.Phase{v1alpha1.PhaseSucceeded, v1alpha1.PhaseFailed} {
		if value(ended, phase(p)) < 0 {
			t.Errorf("no first value for %s", p)
		}
	}

	failed := readyJob("b")
	failed.Status.Phase = v1alpha1.PhaseFailed
	fresh := readyJob("c")
	fresh.Status = v1alpha1.FFmpegJobStatus{}
	observeFFmpegJobs([]v1alpha1.FFmpegJob{*readyJob("a"), *failed, *fresh})
	if p, f, r := value(current, phase(v1alpha1.PhasePending)), value(current, phase(v1alpha1.PhaseFailed)), value(current, phase(v1alpha1.PhaseRunning)); p != 2 || f != 1 || r != 0 {
		t.Errorf("%v pending, %v failed, %v running", p, f, r)
	}
	observeFFmpegJobs(nil)
	if f := value(current, phase(v1alpha1.PhaseFailed)); f != 0 {
		t.Errorf("%v failed after the last one was deleted", f)
	}

	worker := map[string]string{"library": "", "worker": "metrics-worker"}
	for _, end := range []batchv1.JobConditionType{batchv1.JobComplete, batchv1.JobFailed} {
		p, exit, result := v1alpha1.PhaseSucceeded, int32(0), success
		if end == batchv1.JobFailed {
			p, exit, result = v1alpha1.PhaseFailed, convert.ExitPermanent, convert.Report{Error: "broken"}
		}
		before := value(ended, phase(p))
		j := readyJob("x")
		job, err := newFFmpegJob(&Options{}, j, &v1alpha1.TranscodeProfile{})
		if err != nil {
			t.Fatal(err)
		}
		job.OwnerReferences = []metav1.OwnerReference{{APIVersion: v1alpha1.GroupVersion.String(), Kind: "FFmpegJob", Name: j.Name, UID: j.UID, Controller: new(true)}}
		job.Status.Conditions = []batchv1.JobCondition{{Type: end, Status: corev1.ConditionTrue, LastTransitionTime: metav1.Now()}}
		message, err := json.Marshal(result)
		if err != nil {
			t.Fatal(err)
		}
		pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "x", Namespace: "n", Labels: map[string]string{batchv1.JobNameLabel: job.Name}},
			Spec: corev1.PodSpec{NodeName: "metrics-worker"}, Status: corev1.PodStatus{ContainerStatuses: []corev1.ContainerStatus{{Name: containerName,
				State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{ExitCode: exit, Message: string(message)}}}}}}
		c := fakeServer(t, interceptor.Funcs{}, j, job, pod)
		r := &FFmpegJobReconciler{Client: c, Live: c, Options: &Options{KeepSucceeded: day}, Refused: &refusals{}, Events: events.NewFakeRecorder(9)}
		for range 2 { // the second time, nothing is new
			if _, err := r.Reconcile(t.Context(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(j)}); err != nil {
				t.Fatal(err)
			}
		}
		if got := value(ended, phase(p)) - before; got != 1 {
			t.Errorf("%s counted %v times", p, got)
		}
	}
	if f, s := value("ffkube_transcode_frames_total", worker), value("ffkube_transcode_seconds_total", worker); f != 34000 || s != 3600 {
		t.Errorf("%v frames in %v seconds", f, s)
	}
}

// Flux would create a removed FFmpegJob again, and the conversion would repeat.
func TestFinishedFFmpegJobStays(t *testing.T) {
	for _, tc := range []struct {
		phase   v1alpha1.Phase
		ago     time.Duration
		wantJob bool
	}{
		{v1alpha1.PhaseSucceeded, 50 * time.Minute, true},
		{v1alpha1.PhaseSucceeded, 99 * day, false},
		{v1alpha1.PhaseFailed, 99 * day, true},
	} {
		j := readyJob("x")
		j.Status.Phase, j.Status.File, j.Status.CompletionTime = tc.phase, "in/film.mkv", new(metav1.NewTime(time.Now().Add(-tc.ago)))
		job, err := newFFmpegJob(&Options{}, j, &v1alpha1.TranscodeProfile{})
		if err != nil {
			t.Fatal(err)
		}
		job.OwnerReferences = []metav1.OwnerReference{{APIVersion: v1alpha1.GroupVersion.String(), Kind: "FFmpegJob", Name: j.Name, UID: j.UID, Controller: new(true)}}
		c := fakeServer(t, interceptor.Funcs{}, j, job)
		r := &FFmpegJobReconciler{Client: c, Live: c, Options: &Options{KeepSucceeded: 7 * day}, Refused: &refusals{}}
		if _, err := r.Reconcile(t.Context(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(j)}); err != nil {
			t.Fatal(err)
		}
		var after v1alpha1.FFmpegJob
		if err := c.Get(t.Context(), client.ObjectKeyFromObject(j), &after); err != nil || after.Status.Phase != tc.phase {
			t.Errorf("%s %s ago: %v, %+v", tc.phase, tc.ago, err, after.Status)
		}
		if got := jobNames(t, c) != ""; got != tc.wantJob {
			t.Errorf("%s %s ago: Job %v, want %v", tc.phase, tc.ago, got, tc.wantJob)
		}
	}
}
