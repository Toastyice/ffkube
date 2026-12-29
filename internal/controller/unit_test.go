package controller

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	"github.com/Toastyice/ffkube/api/v1alpha1"
)

func TestScan(t *testing.T) {
	root := t.TempDir()
	for _, f := range []string{"a.mkv", "S 1/b.MP4", "c.txt", ".hidden.mkv", ".partial/d.mkv", "e.mkv.part", "bad\xff.mkv"} {
		p := filepath.Join(root, f)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	_ = os.WriteFile(filepath.Join(root, "empty.mkv"), nil, 0o644)
	_ = os.Symlink(filepath.Join(root, "a.mkv"), filepath.Join(root, "link.mkv"))
	spec := &v1alpha1.MediaLibrarySpec{Extensions: []string{"mkv", ".mp4"}}
	found, err := scan(context.Background(), root, spec, nil, time.Now(), func() {})
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, f := range found.files {
		names = append(names, f.Source)
	}
	if !strings.Contains(found.message(), "1 empty files") {
		t.Errorf("the empty file is not mentioned: %q", found.message())
	}
	if found.badName != 1 || !slices.Equal(names, []string{"S 1/b.MP4", "a.mkv"}) {
		t.Errorf("%q bad names=%d", names, found.badName)
	}
	if _, err := scan(context.Background(), root+"/missing", spec, nil, time.Now(), func() {}); err == nil {
		t.Error("a missing folder must be reported")
	}
}

func TestScanLeavesOut(t *testing.T) {
	root, now := t.TempDir(), time.Now()
	for name, f := range map[string]struct {
		size int
		age  time.Duration
	}{
		"Show/e1.mkv":           {100, 25 * time.Hour},
		"Show/e2.mkv":           {99, 25 * time.Hour},
		"Show/e3.mkv":           {100, 23 * time.Hour},
		"Show/e4.mkv":           {100, 24 * time.Hour},
		"Show/e1-SAMPLE.mkv":    {100, 25 * time.Hour},
		"Show/sample.nfo":       {100, 25 * time.Hour},
		"Show/extras/a.mkv":     {100, 25 * time.Hour},
		"Show/extras/sub/b.mkv": {100, 25 * time.Hour},
		"Show/tomorrow.mkv":     {100, -24 * time.Hour},
	} {
		p := filepath.Join(root, name)
		if err := errors.Join(os.MkdirAll(filepath.Dir(p), 0o755), os.WriteFile(p, make([]byte, f.size), 0o644),
			os.Chtimes(p, now.Add(-f.age), now.Add(-f.age))); err != nil {
			t.Fatal(err)
		}
	}
	names := func(s *scanned) (out []string) {
		for _, f := range s.files {
			out = append(out, f.Source)
		}
		return out
	}
	exclude, err := newExcluder([]string{"Extras", "*sample*"})
	if err != nil {
		t.Fatal(err)
	}
	least := resource.MustParse("100")
	spec := &v1alpha1.MediaLibrarySpec{Extensions: []string{"mkv"}, MinSize: &least, MinAge: &metav1.Duration{Duration: 24 * time.Hour}}
	s, err := scan(t.Context(), root, spec, exclude, now, func() {})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(names(s), []string{"Show/e1.mkv", "Show/e4.mkv"}) {
		t.Errorf("found %q", names(s))
	}
	if want := "; 2 files or folders excluded; 1 files smaller than minSize; 2 files not as old as minAge yet"; s.message() != want {
		t.Errorf("got %q, want %q", s.message(), want)
	}
	s, err = scan(t.Context(), root, &v1alpha1.MediaLibrarySpec{Extensions: []string{"mkv"}}, nil, now, func() {})
	if err != nil || len(s.files) != 8 || s.message() != "" {
		t.Errorf("without filters: %q %q %v", names(s), s.message(), err)
	}
}

func TestExclude(t *testing.T) {
	for _, tc := range []struct {
		pattern, path string
		want          bool
	}{
		{"Extras", "Show/Extras", true}, // the scan then does not look inside
		{"extras", "Extras", true},
		{"Extras", "Show/Extras 2", false},
		{"*-sample.*", "a/b/Film-Sample.mkv", true},
		{"*-sample.*", "a-sample.b/x.mkv", false}, // the folder matches by itself
		{"*-sample.*", "sample.mkv", false},
		{"**/Extras/**", "Show/Extras/a.mkv", true},
		{"**/Extras/**", "Extras/a/b.mkv", true},
		{"**/Extras/**", "Show/Extras", true},
		{"Old/*", "Old/a.mkv", true},
		{"Old/*", "New/Old/a.mkv", false},
		{"Old/*.mkv", "Old/x/a.mkv", false},
		{"Old/**/*.mkv", "Old/x/y/a.mkv", true},
		{"Old/**/*.mkv", "Old/a.mkv", true},
		{"**/a/**/b/c", "a/b/x/a/b/c", true},
		{"**/a/b", "a/b/c", false},
		{"a/b", "a", false},
		{"S0[1-3]", "Show/S02", true},
		{"ÜBER*", "über uns.mkv", true},
		{strings.Repeat("**/a/", 60) + "b", strings.Repeat("a/", 60) + "c", false}, // must not take ages
	} {
		e, err := newExcluder([]string{"never", tc.pattern})
		if err != nil {
			t.Fatal(err)
		}
		if got := e.matches(tc.path); got != tc.want {
			t.Errorf("%.40q on %.40q: %v, want %v", tc.pattern, tc.path, got, tc.want)
		}
	}
	for _, p := range []string{"[", "a/[b", "a[]b", "/a", "a/", "a//b", ""} {
		if _, err := newExcluder([]string{p}); err == nil {
			t.Errorf("%q must be refused", p)
		}
	}
}

func TestSettle(t *testing.T) {
	s, t0 := settler{}, time.Unix(1000, 0)
	at := func(sec, size int64) int {
		return len(s.settled([]foundFile{{Source: "a", Size: size, ModTime: t0}}, 2*time.Minute, t0.Add(time.Duration(sec)*time.Second)))
	}
	if at(0, 1) != 0 || at(100, 2) != 0 || at(130, 2) != 0 || at(219, 2) != 0 || at(220, 2) != 1 {
		t.Error("a growing file must wait until it has been stable")
	}
	s.settled(nil, 0, t0)
	if len(s) != 0 {
		t.Error("gone files are not forgotten")
	}
}

func TestCheckPaths(t *testing.T) {
	good := v1alpha1.MediaLibrarySpec{InputPath: "a/in", OutputPath: "a/out", StagingPath: "a/.staging", Trash: v1alpha1.TrashSpec{Path: "a/.trash"}}
	if err := checkPaths(&good); err != nil {
		t.Error(err)
	}
	for _, p := range []string{"/abs", "../up", ".", "a/in", "a/in/x", "a", "a/x/../out"} {
		bad := good
		bad.StagingPath = p
		if checkPaths(&bad) == nil {
			t.Errorf("%q accepted", p)
		}
	}
}

func TestCandidates(t *testing.T) {
	lib := func(prio int32, suspend bool) *v1alpha1.MediaLibrary {
		return &v1alpha1.MediaLibrary{Spec: v1alpha1.MediaLibrarySpec{Priority: prio, Suspend: suspend, OutputPath: fmt.Sprint("out", prio)}}
	}
	libs := map[string]*v1alpha1.MediaLibrary{"anime": lib(10, false), "gameplay": lib(0, false), "off": lib(99, true)}
	mk := func(name, library, source string, age int64, change ...func(*v1alpha1.Transcode)) v1alpha1.Transcode {
		tr := v1alpha1.Transcode{ObjectMeta: metav1.ObjectMeta{Name: name},
			Spec:   v1alpha1.TranscodeSpec{Library: library, Source: source, SourceModTime: metav1.Unix(-age, 0)},
			Status: v1alpha1.TranscodeStatus{Phase: v1alpha1.PhasePending}}
		for _, c := range change {
			c(&tr)
		}
		return tr
	}
	all := []v1alpha1.Transcode{
		mk("game-oldest", "gameplay", "g", 999),
		mk("anime-new", "anime", "n", 1),
		mk("anime-old", "anime", "o", 5),
		mk("suspended-library", "off", "x", 9),
		mk("no-library", "gone", "x", 9),
		mk("suspended", "anime", "s", 9, func(t *v1alpha1.Transcode) { t.Spec.Suspend = true }),
		mk("failed", "anime", "f", 9, func(t *v1alpha1.Transcode) { t.Status.Phase = v1alpha1.PhaseFailed }),
		mk("running", "anime", "r", 9),
		mk("replaced-while-running", "anime", "r", 8),
		mk("same-result-as-running", "anime", "r.mp4", 8),
		mk("held", "anime", "show/h.mkv", 9, func(t *v1alpha1.Transcode) { t.Status.Phase = v1alpha1.PhaseHeld }),
		mk("same-result-as-held", "anime", "show/h.mp4", 9),
		mk("same-name-elsewhere", "gameplay", "r.mp4", 1),
		mk("twice-new-entry", "gameplay", "t", 2, func(t *v1alpha1.Transcode) { t.CreationTimestamp = metav1.Unix(200, 0) }),
		mk("twice-old-entry", "gameplay", "t", 3, func(t *v1alpha1.Transcode) { t.CreationTimestamp = metav1.Unix(100, 0) }),
	}
	var got []string
	for _, c := range candidates(all, []batchv1.Job{{ObjectMeta: metav1.ObjectMeta{Name: "running"}}}, libs) {
		got = append(got, c.Name)
	}
	if want := []string{"anime-old", "anime-new", "game-oldest", "twice-new-entry", "same-name-elsewhere"}; !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

func TestFreeNodes(t *testing.T) {
	node := func(name string, ready corev1.ConditionStatus, cordoned bool, taints ...corev1.Taint) corev1.Node {
		return corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: name}, Spec: corev1.NodeSpec{Unschedulable: cordoned, Taints: taints},
			Status: corev1.NodeStatus{Conditions: []corev1.NodeCondition{{Type: corev1.NodeReady, Status: ready}}}}
	}
	job := func(uid string, done bool) batchv1.Job {
		j := batchv1.Job{ObjectMeta: metav1.ObjectMeta{UID: types.UID(uid)}}
		if done {
			j.Status.Conditions = []batchv1.JobCondition{{Type: batchv1.JobComplete, Status: corev1.ConditionTrue}}
		}
		return j
	}
	pod := func(job, node string, phase corev1.PodPhase) corev1.Pod {
		return corev1.Pod{ObjectMeta: metav1.ObjectMeta{OwnerReferences: []metav1.OwnerReference{{UID: types.UID(job)}}},
			Spec: corev1.PodSpec{NodeName: node}, Status: corev1.PodStatus{Phase: phase}}
	}
	ok := []corev1.Node{node("1", "True", false), node("2", "True", false), node("3", "True", false)}
	sized := func(name, memory string) corev1.Node {
		n := node(name, "True", false)
		n.Status.Allocatable = corev1.ResourceList{corev1.ResourceMemory: resource.MustParse(memory)}
		return n
	}
	sizes := []corev1.Node{sized("small", "2Gi"), sized("large", "32Gi"), sized("middle", "8Gi")}
	needs := func(memory string) batchv1.Job {
		j := job("needs "+memory, false)
		j.Spec.Template.Spec.Containers = []corev1.Container{{Resources: corev1.ResourceRequirements{
			Requests: corev1.ResourceList{corev1.ResourceMemory: resource.MustParse(memory)}}}}
		return j
	}
	for _, tc := range []struct {
		name  string
		nodes []corev1.Node
		jobs  []batchv1.Job
		pods  []corev1.Pod
		want  string
	}{
		{"idle", ok, nil, nil, "1 2 3"},
		{"bad nodes", []corev1.Node{node("1", "False", false), node("2", "True", true),
			node("3", "True", false, corev1.Taint{Effect: corev1.TaintEffectNoSchedule}), node("4", "True", false)}, nil, nil, "4"},
		{"one running, one waiting", ok, []batchv1.Job{job("a", false), job("b", false)}, []corev1.Pod{pod("a", "1", corev1.PodRunning)}, "3"},
		{"finished ones do not count", ok, []batchv1.Job{job("a", true)}, []corev1.Pod{pod("a", "1", corev1.PodSucceeded)}, "1 2 3"},
		{"between retries the slot stays reserved", ok, []batchv1.Job{job("a", false)}, []corev1.Pod{pod("a", "1", corev1.PodFailed)}, "2 3"},
		{"running on a cordoned node", []corev1.Node{node("1", "True", true), node("2", "True", false)},
			[]batchv1.Job{job("a", false)}, []corev1.Pod{pod("a", "1", corev1.PodRunning)}, "2"},
		{"a waiting Job keeps the smallest node that fits", sizes, []batchv1.Job{needs("4Gi")}, nil, "small large"},
		{"only the large node fits", sizes, []batchv1.Job{needs("30Gi")}, nil, "small middle"},
		{"one that waits for a busy node blocks nothing else", sizes, []batchv1.Job{job("a", false), needs("30Gi")},
			[]corev1.Pod{pod("a", "large", corev1.PodRunning)}, "small middle"},
	} {
		var names []string
		all, stuck := (&Options{}).places(tc.nodes, tc.jobs, tc.pods)
		for _, p := range all {
			if p.open() {
				names = append(names, p.node.Name)
			}
		}
		if len(stuck) > 0 {
			t.Errorf("%s: %d stuck", tc.name, len(stuck))
		}
		if got := strings.Join(names, " "); got != tc.want {
			t.Errorf("%s: got %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestHasOrphan(t *testing.T) {
	pod := func(phase corev1.PodPhase) corev1.Pod {
		return corev1.Pod{ObjectMeta: metav1.ObjectMeta{OwnerReferences: []metav1.OwnerReference{{UID: "a", Controller: new(true)}}},
			Status: corev1.PodStatus{Phase: phase}}
	}
	jobs := []batchv1.Job{{ObjectMeta: metav1.ObjectMeta{UID: "a"}}}
	if hasOrphan(jobs, []corev1.Pod{pod(corev1.PodRunning)}) || hasOrphan(nil, []corev1.Pod{pod(corev1.PodSucceeded)}) {
		t.Error("found an orphan where there is none")
	}
	if !hasOrphan(nil, []corev1.Pod{pod(corev1.PodRunning)}) {
		t.Error("did not find the orphan")
	}
}

func TestConverterImage(t *testing.T) {
	for in, want := range map[string]string{
		"reg.example:5000/x/ffkube/operator:7-dev":        "reg.example:5000/x/ffkube/converter:7-dev",
		"reg.example/ffkube/operator:7@sha256:0123456789": "reg.example/ffkube/converter:7",
		"operator:dev":                           "converter:dev",
		"reg.example/ffkube/operator":            "",
		"reg.example:5000/ffkube/operator":       "",
		"reg.example/ffkube/operator@sha256:012": "",
		"reg.example/other:7":                    "",
	} {
		if got, err := ConverterImage(in); got != want || (err == nil) != (want != "") {
			t.Errorf("%s: got %q, %v, want %q", in, got, err, want)
		}
	}
}

func TestShortName(t *testing.T) {
	for source, want := range map[string]string{
		"2026-12-20 11-18-00.mp4":  "2026-12-20 11-18-00.mp4",
		"Sword art online/ep1.mkv": "Sword art online/ep1.mkv",
		"A Show/Season 01/[Group] A Show With a Long Name - 08 (1080p) [02313475].mkv":    "A Show/Season 01/[Group] ...Name - 08 (1080p) [02313475].mkv",
		"[Group] A Show With a Rather Long Name That Goes On - 08 (1080p) [02313475].mkv": "[Group] A Show With a Rat...s On - 08 (1080p) [02313475].mkv",
		strings.Repeat("é", 60): strings.Repeat("é", 60),
		strings.Repeat("é", 61): strings.Repeat("é", 25) + "..." + strings.Repeat("é", 32),
	} {
		if got := shortName(source); got != want {
			t.Errorf("%q: got %q, want %q", source, got, want)
		}
	}
}

func TestEscape(t *testing.T) {
	if got := escape("cost $(HOME) $5"); got != "cost $$(HOME) $$5" || strings.Count(got, "$")%2 != 0 {
		t.Error(got)
	}
}

// If the outdated entry cannot be removed, the new version must wait, or
// both would be in the queue.
func TestReplacedFileWaitsForOldEntry(t *testing.T) {
	scheme := runtime.NewScheme()
	if err := v1alpha1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	lib := &v1alpha1.MediaLibrary{ObjectMeta: metav1.ObjectMeta{Name: "a", Namespace: "n", UID: "1"}}
	old := &v1alpha1.Transcode{ObjectMeta: metav1.ObjectMeta{Name: "a-old", Namespace: "n", Labels: map[string]string{labelLibrary: "a"}},
		Spec: v1alpha1.TranscodeSpec{Library: "a", Source: "x.mkv"}, Status: v1alpha1.TranscodeStatus{Phase: v1alpha1.PhasePending}}
	conflict := true
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(old).WithInterceptorFuncs(interceptor.Funcs{
		Delete: func(ctx context.Context, w client.WithWatch, o client.Object, opts ...client.DeleteOption) error {
			if conflict {
				return apierrors.NewConflict(schema.GroupResource{}, o.GetName(), nil)
			}
			return w.Delete(ctx, o, opts...)
		},
	}).Build()
	r := &LibraryReconciler{Client: c}
	names := func() (out []string) {
		var l v1alpha1.TranscodeList
		if err := c.List(context.Background(), &l); err != nil {
			t.Fatal(err)
		}
		for _, i := range l.Items {
			out = append(out, i.Name)
		}
		return out
	}
	now := foundFile{Source: "x.mkv", Size: 5, ModTime: time.Unix(9, 0)}
	if err := r.queue(context.Background(), lib, []foundFile{now}); err == nil || !slices.Equal(names(), []string{"a-old"}) {
		t.Errorf("%v %v", names(), err)
	}
	conflict = false
	if err := r.queue(context.Background(), lib, []foundFile{now}); err != nil || !slices.Equal(names(), []string{now.name("a")}) {
		t.Errorf("%v %v", names(), err)
	}
}

// The fake client forces the moment that a cluster test meets only by chance:
// the pod has a node, but the operator has not looked since.
func TestSuspendedBeforeRunningWasSeen(t *testing.T) {
	scheme := runtime.NewScheme()
	for _, add := range []func(*runtime.Scheme) error{v1alpha1.AddToScheme, batchv1.AddToScheme, corev1.AddToScheme} {
		if err := add(scheme); err != nil {
			t.Fatal(err)
		}
	}
	meta := metav1.ObjectMeta{Name: "a", Namespace: "n", UID: "1"}
	tr := &v1alpha1.Transcode{ObjectMeta: meta, Spec: v1alpha1.TranscodeSpec{Library: "a", Source: "x.mkv", Suspend: true},
		Status: v1alpha1.TranscodeStatus{Phase: v1alpha1.PhasePending}}
	job := &batchv1.Job{ObjectMeta: meta}
	job.CreationTimestamp = metav1.Now() // the API server would set it
	if err := controllerutil.SetControllerReference(tr, job, scheme); err != nil {
		t.Fatal(err)
	}
	pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "a-pod", Namespace: "n", Labels: map[string]string{batchv1.JobNameLabel: "a"}},
		Spec: corev1.PodSpec{NodeName: "worker1"}, Status: corev1.PodStatus{Phase: corev1.PodRunning}}
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(tr, job, pod).WithStatusSubresource(tr).Build()
	r := &TranscodeReconciler{Client: c, Live: c, Options: &Options{}, Refused: &refusals{}}
	key := client.ObjectKeyFromObject(tr)
	if _, err := r.Reconcile(t.Context(), ctrl.Request{NamespacedName: key}); err != nil {
		t.Fatal(err)
	}
	if err := c.Get(t.Context(), key, tr); err != nil {
		t.Fatal(err)
	}
	if s := tr.Status; s.Phase != v1alpha1.PhaseRunning || s.Node != "worker1" || s.StartTime == nil || s.Message != "stopping" {
		t.Errorf("got %+v, want Running on worker1, stopping", s)
	}
	if err := c.Get(t.Context(), key, job); !apierrors.IsNotFound(err) {
		t.Errorf("the job was not deleted: %v", err)
	}
}

func TestOutdated(t *testing.T) {
	entry := func(phase v1alpha1.Phase, started bool) *v1alpha1.Transcode {
		t := &v1alpha1.Transcode{Status: v1alpha1.TranscodeStatus{Phase: phase}}
		if started {
			t.Status.StartTime = new(metav1.Now())
		}
		return t
	}
	const report, convert = v1alpha1.ModeReport, v1alpha1.ModeConvert
	for _, tc := range []struct {
		phase                  v1alpha1.Phase
		started, present, want bool
		mode                   v1alpha1.LibraryMode
	}{
		{v1alpha1.PhasePending, false, true, false, convert},
		{v1alpha1.PhasePending, false, false, true, convert},
		{v1alpha1.PhasePending, true, false, false, convert}, // the original may be in the trash
		{v1alpha1.PhaseReported, false, true, false, report},
		{v1alpha1.PhaseReported, false, false, true, report},
		{v1alpha1.PhaseReported, false, true, true, convert},
		{v1alpha1.PhaseReported, false, true, true, ""},    // the default
		{v1alpha1.PhaseFailed, false, true, true, convert}, // only the report failed
		{v1alpha1.PhaseFailed, true, true, false, convert},
		{v1alpha1.PhaseFailed, true, false, false, report},
		{v1alpha1.PhaseSucceeded, true, false, false, convert},
		{v1alpha1.PhaseSucceeded, true, false, false, report},
		{v1alpha1.PhaseRunning, false, true, false, convert},
	} {
		if got := outdated(entry(tc.phase, tc.started), tc.present, tc.mode); got != tc.want {
			t.Errorf("%+v: got %v", tc, got)
		}
	}
}

func TestOverlappingLibraries(t *testing.T) {
	lib := func(name, base, staging string) v1alpha1.MediaLibrary {
		return v1alpha1.MediaLibrary{ObjectMeta: metav1.ObjectMeta{Name: name}, Spec: v1alpha1.MediaLibrarySpec{
			InputPath: base + "/in", OutputPath: base + "/out", StagingPath: staging, Trash: v1alpha1.TrashSpec{Path: base + "/.trash"}}}
	}
	all := []v1alpha1.MediaLibrary{lib("a", "a", "a/.staging"), lib("ab", "ab", "ab/.staging"), lib("c", "c", "a/.staging/c")}
	if err := checkOverlap(&all[1], all); err != nil {
		t.Error(err)
	}
	if checkOverlap(&all[0], all) == nil || checkOverlap(&all[2], all) == nil {
		t.Error("shared staging accepted")
	}

	// Two inputs may feed one output, but nothing else may be shared.
	for name, tc := range map[string]struct {
		change func(*v1alpha1.MediaLibrarySpec)
		ok     bool
	}{
		"same output":             {func(s *v1alpha1.MediaLibrarySpec) { s.OutputPath = "a/out/" }, true},
		"output inside output":    {func(s *v1alpha1.MediaLibrarySpec) { s.OutputPath = "a/out/b" }, false},
		"output is other's input": {func(s *v1alpha1.MediaLibrarySpec) { s.OutputPath = "a/in" }, false},
		"input is other's output": {func(s *v1alpha1.MediaLibrarySpec) { s.InputPath = "a/out" }, false},
		"same input":              {func(s *v1alpha1.MediaLibrarySpec) { s.InputPath, s.OutputPath = "a/in", "a/out" }, false},
		"same trash":              {func(s *v1alpha1.MediaLibrarySpec) { s.Trash.Path = "a/.trash" }, false},
	} {
		pair := []v1alpha1.MediaLibrary{lib("a", "a", "a/.staging"), lib("b", "b", "b/.staging")}
		tc.change(&pair[1].Spec)
		for i := range pair {
			if err := checkOverlap(&pair[i], pair); (err == nil) != tc.ok {
				t.Errorf("%s, seen from %s: %v", name, pair[i].Name, err)
			}
		}
	}
}

func TestConverting(t *testing.T) {
	all := []corev1.Node{{ObjectMeta: metav1.ObjectMeta{Name: "a"}}, {ObjectMeta: metav1.ObjectMeta{Name: "b"}}, {ObjectMeta: metav1.ObjectMeta{Name: "c"}}}
	o := Options{}
	if got := o.converting(slices.Clone(all)); len(got) != 3 {
		t.Errorf("without a choice: %d nodes", len(got))
	}
	o.Nodes = []string{"a", "c", "typo"}
	if got := o.converting(slices.Clone(all)); len(got) != 2 || got[0].Name != "a" || got[1].Name != "c" {
		t.Errorf("got %v", got)
	}
	all[2].Labels = map[string]string{labelMaxConversions: "0"}
	if got := o.converting(slices.Clone(all)); len(got) != 1 || got[0].Name != "a" {
		t.Errorf("a node with the limit 0 converts: %v", got)
	}
}

func TestNoNodeFor(t *testing.T) {
	node := func(cpu, memory, disk string) corev1.Node {
		return corev1.Node{Status: corev1.NodeStatus{Allocatable: amounts(cpu, memory, disk)}}
	}
	small, large := node("4", "8Gi", "100Gi"), node("16", "8Gi", "50Gi")
	// A control plane does not count, however large. A cordoned worker does.
	controlPlane, cordoned := node("99", "99Gi", "999Gi"), small
	controlPlane.Spec.Taints = []corev1.Taint{{Key: "node-role.kubernetes.io/control-plane", Effect: corev1.TaintEffectNoSchedule}}
	cordoned.Spec.Taints = []corev1.Taint{{Key: corev1.TaintNodeUnschedulable, Effect: corev1.TaintEffectNoSchedule}}
	for _, tc := range []struct {
		name  string
		nodes []corev1.Node
		needs corev1.ResourceList
		want  string // part of the message
	}{
		{"just fits", []corev1.Node{small}, amounts("4", "8Gi", "100Gi"), ""},
		{"disk", []corev1.Node{small, large}, amounts("1", "1Gi", "101Gi"), "101.00 GiB of local disk, but the largest worker has 100.00 GiB"},
		{"memory", []corev1.Node{small, large}, amounts("1", "9Gi", "1Gi"), "9.00 GiB of memory, but the largest worker has 8.00 GiB"},
		{"cpu", []corev1.Node{small, large}, amounts("16500m", "1Gi", "1Gi"), "16.5 cores of CPU, but the largest worker has 16 cores"},
		{"not together on one node", []corev1.Node{small, large}, amounts("8", "1Gi", "80Gi"), "no single worker"},
		{"no nodes", nil, amounts("1", "1Gi", "1Gi"), "no node accepts"},
		{"control plane", []corev1.Node{controlPlane}, amounts("1", "1Gi", "1Gi"), "no node accepts"},
		{"control plane and a small worker", []corev1.Node{controlPlane, small}, amounts("5", "1Gi", "1Gi"), "largest worker has 4 cores"},
		{"cordoned", []corev1.Node{controlPlane, cordoned}, amounts("1", "1Gi", "1Gi"), ""},
	} {
		if got := noNodeFor(tc.nodes, tc.needs); !strings.Contains(got, tc.want) || (got == "") != (tc.want == "") {
			t.Errorf("%s: got %q, want %q", tc.name, got, tc.want)
		}
	}
}

func amounts(cpu, memory, disk string) corev1.ResourceList {
	return corev1.ResourceList{corev1.ResourceCPU: resource.MustParse(cpu), corev1.ResourceMemory: resource.MustParse(memory),
		corev1.ResourceEphemeralStorage: resource.MustParse(disk)}
}

func TestResourcesFor(t *testing.T) {
	o := Options{CPURequest: resource.MustParse("2"), MemoryRequest: resource.MustParse("3Gi"), MemoryLimit: resource.MustParse("8Gi")}
	set := func(cpu, memory string) (a v1alpha1.ResourceAmounts) {
		if cpu != "" {
			a.CPU = new(resource.MustParse(cpu))
		}
		if memory != "" {
			a.Memory = new(resource.MustParse(memory))
		}
		return a
	}
	for _, tc := range []struct {
		name             string
		requests, limits v1alpha1.ResourceAmounts
		want             string // CPU and memory: request/limit
	}{
		{"nothing set", set("", ""), set("", ""), "2/- 3Gi/8Gi"},
		{"everything set", set("4", "6Gi"), set("8", "12Gi"), "4/8 6Gi/12Gi"},
		{"only requests", set("4", "6Gi"), set("", ""), "4/- 6Gi/8Gi"},
		{"only limits", set("", ""), set("8", "4Gi"), "2/8 3Gi/4Gi"},
		{"request above the default limit", set("", "10Gi"), set("", ""), "2/- 10Gi/10Gi"},
		{"limits below the default requests", set("", ""), set("1", "2Gi"), "1/1 2Gi/2Gi"},
	} {
		r := o.resourcesFor(&v1alpha1.ResourcesSpec{Requests: tc.requests, Limits: tc.limits}, 5*gib)
		cpu := "-"
		if l, ok := r.Limits[corev1.ResourceCPU]; ok {
			cpu = l.String()
		}
		got := r.Requests.Cpu().String() + "/" + cpu + " " + r.Requests.Memory().String() + "/" + r.Limits.Memory().String()
		if got != tc.want {
			t.Errorf("%s: got %s, want %s", tc.name, got, tc.want)
		}
		if disk := r.Requests.StorageEphemeral().Value(); disk != 6*gib {
			t.Errorf("%s: %d bytes of disk", tc.name, disk)
		}
	}
}

// The converter must stop before Kubernetes removes its pod, and a node must be able
// to give what the volume may use if the profile says how much that is.
func TestLocalDisk(t *testing.T) {
	o := Options{CPURequest: resource.MustParse("2"), MemoryRequest: resource.MustParse("3Gi"), MemoryLimit: resource.MustParse("8Gi")}
	for _, tc := range []struct {
		scratch         string
		source          int64
		request, volume int64
	}{
		{"", 5 * gib, 6 * gib, 11 * gib},
		{"", 0, gib, gib},
		{"1Gi", 5 * gib, gib, gib},
		{"500Gi", 5 * gib, 500 * gib, 500 * gib},
	} {
		prof := &v1alpha1.TranscodeProfile{}
		if tc.scratch != "" {
			prof.Spec.Resources.Scratch = new(resource.MustParse(tc.scratch))
		}
		job, err := newJob(&o, &v1alpha1.Transcode{Spec: v1alpha1.TranscodeSpec{SourceBytes: tc.source}}, &v1alpha1.MediaLibrary{}, prof)
		if err != nil {
			t.Fatal(err)
		}
		pod := job.Spec.Template.Spec
		c := pod.Containers[0]
		if got := c.Resources.Requests.StorageEphemeral().Value(); got != tc.request {
			t.Errorf("scratch %q: requests %d, want %d", tc.scratch, got, tc.request)
		}
		if limit, ok := c.Resources.Limits[corev1.ResourceEphemeralStorage]; ok {
			t.Errorf("scratch %q: a second limit of %s could be reached first", tc.scratch, limit.String())
		}
		volume := pod.Volumes[1].EmptyDir.SizeLimit.Value()
		if volume != tc.volume {
			t.Errorf("scratch %q: the volume has %d, want %d", tc.scratch, volume, tc.volume)
		}
		guard := int64(0)
		for _, a := range c.Args {
			if v, ok := strings.CutPrefix(a, "--scratch-limit="); ok {
				guard, _ = strconv.ParseInt(v, 10, 64)
			}
		}
		if guard > volume*96/100 || guard < volume*90/100 {
			t.Errorf("scratch %q: the converter stops at %d of %d", tc.scratch, guard, volume)
		}
	}
}

func TestDescribeSuccess(t *testing.T) {
	for _, tc := range []struct {
		source, output int64
		want           string
	}{
		{100, 57, "a.mkv: converted, saved 43%"},
		{100, 420, "a.mkv: converted, 4.2 times larger"},
		{100, 0, "a.mkv: no result"},
	} {
		tr := &v1alpha1.Transcode{Spec: v1alpha1.TranscodeSpec{Source: "a.mkv", SourceBytes: tc.source},
			Status: v1alpha1.TranscodeStatus{Action: "converted", OutputBytes: tc.output, Message: "no result"}}
		if got := describeSuccess(tr.Spec.Source, tr.Spec.SourceBytes, &tr.Status); got != tc.want {
			t.Errorf("got %q, want %q", got, tc.want)
		}
	}
}

func TestReportOfKilledContainer(t *testing.T) {
	for _, tc := range []struct {
		reason string
		code   int32
		want   string
	}{
		{"OOMKilled", 137, "resources.limits.memory"},
		{"Error", 2, "crashed"},
	} {
		pod := &corev1.Pod{Status: corev1.PodStatus{ContainerStatuses: []corev1.ContainerStatus{{Name: containerName,
			State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{Reason: tc.reason, ExitCode: tc.code}}}}}}
		if got := readReport(pod).Error; !strings.Contains(got, tc.reason) || !strings.Contains(got, tc.want) {
			t.Error(got)
		}
	}
}
