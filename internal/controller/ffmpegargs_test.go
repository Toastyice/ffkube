package controller

import (
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/tools/events"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"github.com/Toastyice/ffkube/api/v1alpha1"
	"github.com/Toastyice/ffkube/internal/convert"
)

// argsJob is an FFmpegJob with arguments instead of a profile.
func argsJob(args ...string) *v1alpha1.FFmpegJob {
	j := readyJob("x")
	j.Spec.ProfileRef, j.Spec.Args = nil, args
	return j
}

func TestFillIn(t *testing.T) {
	inputs := map[string]v1alpha1.SharePath{"file": "a/b's [x].mkv", "subs": "a/x.srt", "odd": "a/x.m'v"}
	got, err := fillIn([]string{"-i", "$(inputs.file)", "-i", "$(inputs.odd)", "-vf", "subtitles=$(inputs.subs):si=0,$(inputs.subs)", "$(HOME)-$1.mkv"}, inputs)
	want := []string{"-i", "/scratch/in/file.mkv", "-i", "/scratch/in/odd", "-vf", "subtitles=/scratch/in/subs.srt:si=0,/scratch/in/subs.srt", "$(HOME)-$1.mkv"}
	if err != nil || !slices.Equal(got, want) {
		t.Errorf("%q, %v", got, err)
	}
	for text, args := range map[string][]string{
		"args has $(inputs.film), but": {"-i", "$(inputs.film)"},
		"does not use the input odd":   {"$(inputs.file)", "$(inputs.subs)"},
	} {
		if _, err := fillIn(args, inputs); err == nil || !strings.Contains(err.Error(), text) {
			t.Errorf("%q: %v", args, err)
		}
	}
}

func TestArgsMustBeAllowed(t *testing.T) {
	for _, allowed := range []bool{false, true} {
		q, _ := queueWith(t, nil)
		q.Options.AllowArgs = allowed
		j := argsJob("-i", "$(inputs.file)", "x.mkv")
		if err := q.Create(t.Context(), j); err != nil {
			t.Fatal(err)
		}
		if _, err := q.Reconcile(t.Context(), ctrl.Request{}); err != nil {
			t.Fatal(err)
		}
		if got := strings.Contains(jobNames(t, q.Client), "ffmpegjob-x"); got != allowed {
			t.Errorf("allowed %v, started %v", allowed, got)
		}
		if _, err := newFFmpegJob(&Options{AllowArgs: allowed}, j, nil); (err == nil) != allowed {
			t.Errorf("allowed %v: %v", allowed, err)
		}
	}
}

// Runs both containers with the arguments of the Job, on real folders.
func TestConverterAcceptsTheArgsJob(t *testing.T) {
	root := t.TempDir()
	bin := filepath.Join(root, "ffkube-converter")
	if out, err := exec.Command("go", "build", "-o", bin, "github.com/Toastyice/ffkube/cmd/ffkube-converter").CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	share, scratch := filepath.Join(root, "share"), filepath.Join(root, "scratch")
	for _, dir := range []string{share + "/in", scratch} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	const odd = "in/cost $(HOME)='x'.mkv"
	if err := os.WriteFile(filepath.Join(share, odd), []byte("film"), 0o644); err != nil {
		t.Fatal(err)
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	// Stands in for ffmpeg: it copies its first argument to its last one, and tries the network.
	script := fmt.Sprintf(`#!/bin/bash
while [ "$1" != -i ]; do shift; done
cat "$2" > "$4"; echo "$3" >> "$4"
if (exec 3<>/dev/tcp/127.0.0.1/%d) 2>/dev/null; then echo online >> "$4"; fi
`, l.Addr().(*net.TCPAddr).Port)
	ffmpeg, plain := filepath.Join(root, "ffmpeg"), filepath.Join(root, "plain")
	if err := os.WriteFile(ffmpeg, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command(ffmpeg, "-i", ffmpeg, "", plain).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if data, _ := os.ReadFile(plain); !strings.HasSuffix(string(data), "\nonline\n") {
		t.Fatal("the script does not reach the network without the converter either")
	}
	j := argsJob("-i", "$(inputs.file)", "$(HOME) $$", "clip.mkv")
	j.Spec.Inputs, j.Spec.Resources = fileInput(odd), &v1alpha1.ResourcesSpec{Scratch: new(resource.MustParse("3Gi"))}
	job, err := newFFmpegJob(&Options{AllowArgs: true}, j, nil)
	if err != nil {
		t.Fatal(err)
	}
	pod := job.Spec.Template.Spec
	if len(pod.InitContainers) != 1 || len(pod.Containers) != 1 || job.Spec.Template.Labels[labelArgs] != "true" {
		t.Fatalf("%+v", pod)
	}
	for _, m := range pod.InitContainers[0].VolumeMounts {
		if m.Name == "media" && !m.ReadOnly {
			t.Error("ffmpeg can write to the share")
		}
	}
	for _, c := range append(pod.InitContainers, pod.Containers...) {
		if got := c.Resources.Requests[corev1.ResourceEphemeralStorage]; got.Value() != 3*gib {
			t.Errorf("%s has scratch %v", c.Name, got)
		}
		if s := c.SecurityContext; !*s.ReadOnlyRootFilesystem || *s.AllowPrivilegeEscalation || len(s.Capabilities.Drop) != 1 {
			t.Errorf("%s has %+v", c.Name, s)
		}
		report := filepath.Join(root, c.Name)
		inPod := strings.NewReplacer("$$", "$", mediaMount+"/", share+"/", "="+inputMount+"/", "="+share+"/", scratchMount, scratch, "/dev/termination-log", report, "=:8080", "=127.0.0.1:0")
		cmd := exec.Command(bin)
		cmd.Env = append(os.Environ(), "PATH="+root+":"+os.Getenv("PATH"))
		for _, a := range c.Args {
			cmd.Args = append(cmd.Args, inPod.Replace(a))
		}
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%s: %v\n%s", c.Name, err, out)
		}
		var got convert.Report
		data, _ := os.ReadFile(report)
		if err := json.Unmarshal(data, &got); err != nil || (got.Result != nil) != (c.Name == containerName) {
			t.Errorf("%s: report %s, %v", c.Name, data, err)
		}
	}
	if data, err := os.ReadFile(filepath.Join(share, "out/clip.mkv")); string(data) != "film$(HOME) $$\n" {
		t.Errorf("the result has %q, %v", data, err)
	}
	// Kubernetes ends the Job without a retry if either container says that it is pointless.
	var names []string
	for _, r := range job.Spec.PodFailurePolicy.Rules {
		if r.OnExitCodes != nil && r.Action == batchv1.PodFailurePolicyActionFailJob {
			names = append(names, *r.OnExitCodes.ContainerName)
		}
	}
	if !slices.Equal(names, []string{ffmpegName, containerName}) {
		t.Errorf("rules for %q", names)
	}
}

func TestReportOfEitherContainer(t *testing.T) {
	ended := func(name string, exit int32, reason, message string) corev1.ContainerStatus {
		return corev1.ContainerStatus{Name: name, State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{ExitCode: exit, Reason: reason, Message: message}}}
	}
	waiting := corev1.ContainerStatus{Name: containerName, State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "PodInitializing"}}}
	pod := func(first, second corev1.ContainerStatus) *corev1.Pod {
		return &corev1.Pod{Status: corev1.PodStatus{InitContainerStatuses: []corev1.ContainerStatus{first}, ContainerStatuses: []corev1.ContainerStatus{second}}}
	}
	if r := readReport(pod(ended(ffmpegName, 10, "Error", `{"error":"no such option"}`), waiting)); r.Error != "no such option" {
		t.Errorf("%+v", r)
	}
	if r := readReport(pod(ended(ffmpegName, 137, "OOMKilled", ""), waiting)); !strings.Contains(r.Error, "limits.memory") || strings.Contains(r.Error, "profile") {
		t.Errorf("%+v", r)
	}
	if r := readReport(pod(ended(ffmpegName, 0, "Completed", "{}"), ended(containerName, 0, "Completed", `{"result":{"output":"x"}}`))); r.Error != "" || r.Result == nil {
		t.Errorf("%+v", r)
	}
}

// A clip is no smaller version of the film, so nothing was saved.
func TestEventOfArgs(t *testing.T) {
	j := argsJob("-i", "$(inputs.file)", "x.mkv")
	j.Status.SourceBytes = 1000
	after := j.DeepCopy()
	after.Status.Phase, after.Status.Action, after.Status.Output, after.Status.OutputBytes = v1alpha1.PhaseSucceeded, "created", "x.mkv", 10
	rec := events.NewFakeRecorder(1)
	(&FFmpegJobReconciler{Events: rec}).announce(j, after)
	if got := <-rec.Events; !strings.Contains(got, "in/film.mkv: created x.mkv") {
		t.Error(got)
	}
}

func TestArgsJobStatus(t *testing.T) {
	root := t.TempDir()
	for name, size := range map[string]int{"a.mkv": 5, "b.srt": 3} {
		if err := os.WriteFile(filepath.Join(root, name), make([]byte, size), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	node := &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "n1"}, Status: corev1.NodeStatus{Allocatable: corev1.ResourceList{corev1.ResourceEphemeralStorage: resource.MustParse("2Gi")}}}
	for name, tc := range map[string]struct {
		off    bool
		change func(*v1alpha1.FFmpegJobSpec)
		want   string
	}{
		"fine":          {false, func(*v1alpha1.FFmpegJobSpec) {}, ""},
		"not allowed":   {true, func(*v1alpha1.FFmpegJobSpec) {}, "conversion.allowArgs"},
		"unused input":  {false, func(s *v1alpha1.FFmpegJobSpec) { s.Args = s.Args[:2] }, "does not use the input subs"},
		"missing input": {false, func(s *v1alpha1.FFmpegJobSpec) { s.Inputs["subs"] = "c.srt" }, "c.srt does not exist"},
		"input outside": {false, func(s *v1alpha1.FFmpegJobSpec) { s.Inputs["subs"] = "../c.srt" }, "inputs.subs must be below"},
		"large scratch": {false, func(s *v1alpha1.FFmpegJobSpec) {
			s.Resources = &v1alpha1.ResourcesSpec{Scratch: new(resource.MustParse("9Gi"))}
		}, "needs 9.00 GiB of local disk"},
	} {
		j := argsJob("-i", "$(inputs.film)", "-i", "$(inputs.subs)", "x.mkv")
		j.Spec.Inputs = map[string]v1alpha1.SharePath{"film": "a.mkv", "subs": "b.srt"}
		tc.change(&j.Spec)
		j.Status = v1alpha1.FFmpegJobStatus{}
		c := fakeServer(t, interceptor.Funcs{}, j, node)
		r := &FFmpegJobReconciler{Client: c, Live: c, Options: &Options{MediaRoot: root, AllowArgs: !tc.off}, Refused: &refusals{}}
		if _, err := r.Reconcile(t.Context(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(j)}); err != nil {
			t.Fatal(err)
		}
		if err := c.Get(t.Context(), client.ObjectKeyFromObject(j), j); err != nil {
			t.Fatal(err)
		}
		if s := j.Status; s.Phase != v1alpha1.PhasePending || !strings.Contains(s.Message, tc.want) || (tc.want == "") != (s.Message == "" && s.SourceBytes == 8 && s.SourceModTime != nil) {
			t.Errorf("%s: %+v", name, s)
		}
		if j.Status.File == "" {
			t.Errorf("%s: no file in the list", name)
		}
	}
}

func TestFFmpegArgs(t *testing.T) {
	t.Parallel()
	c := startCluster(t, "ffmpegargs", func(o *Options) { o.AllowArgs = true })
	c.file("movies/film.mkv", time.Hour)
	job := func(name string) *v1alpha1.FFmpegJob {
		return &v1alpha1.FFmpegJob{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: c.ns}, Spec: v1alpha1.FFmpegJobSpec{
			Inputs: fileInput("movies/film.mkv"), OutputPath: "clips", Args: []string{"-i", "$(inputs.file)", "-t", "10", "clip.mkv"}}}
	}
	get := func(name string) *v1alpha1.FFmpegJob {
		var j v1alpha1.FFmpegJob
		c.must(c.Get(c.ctx, client.ObjectKey{Namespace: c.ns, Name: name}, &j))
		return &j
	}

	t.Log("mistakes are refused")
	for i, tc := range []struct {
		change func(*v1alpha1.FFmpegJobSpec)
		want   string
	}{
		{func(s *v1alpha1.FFmpegJobSpec) { s.Args = nil }, "either profileRef or args"},
		{func(s *v1alpha1.FFmpegJobSpec) { s.ProfileRef = &v1alpha1.ProfileRef{Name: "p"} }, "either profileRef or args"},
		{func(s *v1alpha1.FFmpegJobSpec) { s.Args = append([]string{"ffmpeg"}, s.Args...) }, "after the word ffmpeg"},
		{func(s *v1alpha1.FFmpegJobSpec) { s.Inputs = nil }, "inputs"},
		{func(s *v1alpha1.FFmpegJobSpec) { s.Inputs["A b"] = "x" }, "names of inputs"},
		{func(s *v1alpha1.FFmpegJobSpec) { s.Inputs["b"] = "" }, "inputs.b"},
		{func(s *v1alpha1.FFmpegJobSpec) {
			s.Args, s.ProfileRef, s.Inputs["b"] = nil, &v1alpha1.ProfileRef{Name: "p"}, "x"
		}, "inputs has only file"},
		{func(s *v1alpha1.FFmpegJobSpec) {
			s.Args, s.ProfileRef, s.Resources = nil, &v1alpha1.ProfileRef{Name: "p"}, &v1alpha1.ResourcesSpec{}
		}, "resources is only for args"},
	} {
		j := job(fmt.Sprint("bad", i))
		tc.change(&j.Spec)
		if err := c.Create(c.ctx, j); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("want %q, got %v", tc.want, err)
		}
	}

	t.Log("progress while Kubernetes still calls the pod pending")
	c.create(job("clip"))
	p := c.podOfJob("clip", func() string { return "ffmpegjob-clip" })
	p.Status.Phase = corev1.PodPending
	p.Status.InitContainerStatuses = []corev1.ContainerStatus{{Name: ffmpegName, State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "ErrImagePull", Message: "no such image"}}}}
	c.must(c.Status().Update(c.ctx, p))
	c.eventually("why it does not start", func() (bool, string) {
		s := get("clip").Status
		return s.Message == "ErrImagePull: no such image", fmt.Sprintf("%+v", s)
	})
	p.Status.InitContainerStatuses[0].State = corev1.ContainerState{Running: &corev1.ContainerStateRunning{}}
	c.must(c.Status().Update(c.ctx, p))
	c.eventually("progress", func() (bool, string) {
		s := get("clip").Status
		return s.Phase == v1alpha1.PhaseRunning && s.ProgressPercent == 42 && s.Message == "", fmt.Sprintf("%+v", s)
	})
	for what, change := range map[string]func(*v1alpha1.FFmpegJobSpec){
		"args":   func(s *v1alpha1.FFmpegJobSpec) { s.Args[0] = "-y" },
		"inputs": func(s *v1alpha1.FFmpegJobSpec) { s.Inputs["file"] = "other" },
		"mode":   func(s *v1alpha1.FFmpegJobSpec) { s.Args, s.ProfileRef = nil, &v1alpha1.ProfileRef{Name: "p"} },
	} {
		j := get("clip")
		before := j.DeepCopy()
		change(&j.Spec)
		if err := c.Patch(c.ctx, j, client.MergeFrom(before)); err == nil || !strings.Contains(err.Error(), "only suspend and resources can be changed") {
			t.Errorf("a change of %s: %v", what, err)
		}
	}

	t.Log("wrong arguments are not tried again")
	p.Status.InitContainerStatuses[0].State = corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{ExitCode: convert.ExitPermanent, Message: `{"error":"no such option"}`}}
	p.Status.Phase = corev1.PodFailed
	c.must(c.Status().Update(c.ctx, p))
	c.eventually("the failure", func() (bool, string) {
		s := get("clip").Status
		return s.Phase == v1alpha1.PhaseFailed && s.Message == "no such option", fmt.Sprintf("%+v", s)
	})

	t.Log("a retry takes the new resources")
	j := get("clip")
	before := j.DeepCopy()
	j.Spec.Resources = &v1alpha1.ResourcesSpec{Limits: v1alpha1.ResourceAmounts{Memory: new(resource.MustParse("9Gi"))}}
	j.Annotations = map[string]string{v1alpha1.RetryAnnotation: "1"}
	c.must(c.Patch(c.ctx, j, client.MergeFrom(before)))
	c.eventually("the failed pod is gone", func() (bool, string) {
		c.removeTerminating()
		s := get("clip").Status
		return s.Phase != v1alpha1.PhaseFailed, fmt.Sprintf("%+v", s)
	})
	p = c.podOfJob("clip", func() string { return "ffmpegjob-clip" })
	for _, ct := range append(p.Spec.InitContainers, p.Spec.Containers...) {
		if got := ct.Resources.Limits.Memory(); got.String() != "9Gi" {
			t.Errorf("%s has the memory limit %s", ct.Name, got)
		}
	}
}
