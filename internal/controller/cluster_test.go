package controller

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	coordinationv1 "k8s.io/api/coordination/v1"
	corev1 "k8s.io/api/core/v1"
	eventsv1 "k8s.io/api/events/v1"
	schedulingv1 "k8s.io/api/scheduling/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/rest"
	"k8s.io/utils/ptr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/config"
	"sigs.k8s.io/controller-runtime/pkg/envtest"
	"sigs.k8s.io/controller-runtime/pkg/log/zap"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"
	"sigs.k8s.io/yaml"

	"github.com/Toastyice/ffkube/api/v1alpha1"
	"github.com/Toastyice/ffkube/internal/convert"
)

// The cluster test uses the real API server, scheduler, Job controller and
// garbage collector. Only the nodes are simulated: the test plays kubelet by
// setting pod status. "make test" fetches the programs.

type progressStub struct{}

func (progressStub) RoundTrip(*http.Request) (*http.Response, error) {
	return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"stage":"Encoding","percent":42,"fps":9.4,"speed":0.392,"remainingSeconds":3725}`))}, nil
}

// controlPlane is shared by all tests. Each test has its own namespace,
// workers and operator, so that they can run at the same time.
type controlPlane struct {
	cfg    *rest.Config
	scheme *runtime.Scheme
	env    *envtest.Environment
	stop   []func()
	err    error
}

var plane = sync.OnceValue(startControlPlane)

func TestMain(m *testing.M) {
	minScanInterval = 200 * time.Millisecond
	ctrl.SetLogger(zap.New(zap.WriteTo(io.Discard)))
	code := m.Run()
	if os.Getenv("KUBEBUILDER_ASSETS") != "" {
		for _, stop := range slices.Backward(plane().stop) {
			stop()
		}
	}
	os.Exit(code)
}

func startControlPlane() *controlPlane {
	p := &controlPlane{scheme: runtime.NewScheme()}
	_ = clientgoscheme.AddToScheme(p.scheme)
	_ = v1alpha1.AddToScheme(p.scheme)
	env := &envtest.Environment{CRDDirectoryPaths: []string{"../../config/crd"}, ErrorIfCRDPathMissing: true}
	p.env = env
	if p.cfg, p.err = env.Start(); p.err != nil {
		return p
	}
	p.stop = append(p.stop, func() { _ = env.Stop() })
	user, err := env.AddUser(envtest.User{Name: "system", Groups: []string{"system:masters"}}, nil)
	if err != nil {
		p.err = err
		return p
	}
	kubeconfig, err := user.KubeConfig()
	if err != nil {
		p.err = err
		return p
	}
	f, err := os.CreateTemp("", "kubeconfig-")
	if err != nil {
		p.err = err
		return p
	}
	p.stop = append(p.stop, func() { _ = os.Remove(f.Name()) })
	if _, p.err = f.Write(kubeconfig); p.err != nil {
		return p
	}
	_ = f.Close()
	common := []string{"--kubeconfig=" + f.Name(), "--leader-elect=false", "--secure-port=0"}
	for name, args := range map[string][]string{
		"kube-scheduler":          common,
		"kube-controller-manager": append(slices.Clone(common), "--controllers=job-controller,garbage-collector-controller"),
	} {
		cmd := exec.Command(filepath.Join(os.Getenv("KUBEBUILDER_ASSETS"), name), args...)
		if p.err = cmd.Start(); p.err != nil {
			return p
		}
		p.stop = append(p.stop, func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	}
	return p
}

type cluster struct {
	*testing.T
	client.Client
	ctx   context.Context
	ns    string
	media string
	opts  *Options
}

func startCluster(t *testing.T, ns string, change ...func(*Options)) *cluster {
	return start(t, ns, false, change...)
}

func start(t *testing.T, ns string, program bool, change ...func(*Options)) *cluster {
	t.Helper()
	if os.Getenv("KUBEBUILDER_ASSETS") == "" {
		t.Skip("KUBEBUILDER_ASSETS is not set, use make test")
	}
	p := plane()
	if p.err != nil {
		t.Fatal(p.err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	c := &cluster{T: t, ctx: ctx, ns: ns, media: t.TempDir()}
	var err error
	if c.Client, err = client.New(p.cfg, client.Options{Scheme: p.scheme}); err != nil {
		t.Fatal(err)
	}
	c.opts = &Options{
		Namespace: ns, MediaRoot: c.media, MediaClaim: "media", MoreClaims: []string{"nas2"}, ClaimsRoot: t.TempDir(), Image: "converter:test",
		CPURequest: resource.MustParse("5"), MemoryRequest: resource.MustParse("3Gi"), MemoryLimit: resource.MustParse("8Gi"),
		RunAsUser: 1000, RunAsGroup: 1000, Retries: 1, JobDeadline: time.Hour, KeepSucceeded: time.Hour,
		PollInterval: 500 * time.Millisecond, HTTP: &http.Client{Transport: progressStub{}},
	}
	for _, f := range change {
		f(c.opts)
	}
	c.create(&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: ns,
		Labels: map[string]string{"pod-security.kubernetes.io/enforce": "restricted"}}})
	operatorConfig := c.permissions(p.cfg)
	c.volume("media")
	c.volume("nas2")
	for i := 1; i <= 3; i++ {
		c.opts.Nodes = append(c.opts.Nodes, c.worker(i))
		c.node(c.worker(i))
	}
	c.node(ns + "-other") // not chosen for conversions

	if program {
		c.runProgram(p)
		return c
	}
	mgr, err := ctrl.NewManager(operatorConfig, ctrl.Options{Scheme: p.scheme, Metrics: metricsserver.Options{BindAddress: "0"},
		Controller: config.Controller{SkipNameValidation: new(true)},
		Cache:      CacheOptions(ns)})
	if err != nil {
		t.Fatal(err)
	}
	if err := Setup(mgr, c.opts); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { defer close(done); _ = mgr.Start(ctx) }()
	t.Cleanup(func() { cancel(); <-done })
	return c
}

// permissions installs the shipped RBAC rules in the test's namespace and
// returns a config that has exactly those.
func (c *cluster) permissions(admin *rest.Config) *rest.Config {
	c.Helper()
	data, err := os.ReadFile("../../config/default/rbac.yaml")
	c.must(err)
	text := strings.ReplaceAll(string(data), "namespace: ffkube", "namespace: "+c.ns)
	text = strings.ReplaceAll(text, "ffkube-nodes", "nodes-"+c.ns)
	for doc := range strings.SplitSeq(text, "\n---\n") {
		var o unstructured.Unstructured
		c.must(yaml.Unmarshal([]byte(doc), &o.Object))
		if !strings.HasPrefix(o.GetKind(), "Cluster") {
			o.SetNamespace(c.ns)
		}
		c.create(&o)
	}
	cfg := rest.CopyConfig(admin)
	cfg.Impersonate = rest.ImpersonationConfig{
		UserName: "system:serviceaccount:" + c.ns + ":ffkube",
		Groups:   []string{"system:serviceaccounts", "system:authenticated"},
	}
	return cfg
}

func (c *cluster) worker(i int) string { return fmt.Sprintf("%s-worker%d", c.ns, i) }

func (c *cluster) create(o client.Object) {
	c.Helper()
	if err := c.Create(c.ctx, o); err != nil {
		c.Fatal(err)
	}
}

// volume creates an already bound claim, as there is no volume controller.
func (c *cluster) volume(claim string) {
	size := corev1.ResourceList{corev1.ResourceStorage: resource.MustParse("1Ti")}
	modes := []corev1.PersistentVolumeAccessMode{corev1.ReadWriteMany}
	pv := &corev1.PersistentVolume{ObjectMeta: metav1.ObjectMeta{Name: c.ns + "-" + claim}, Spec: corev1.PersistentVolumeSpec{
		Capacity: size, AccessModes: modes, ClaimRef: &corev1.ObjectReference{Namespace: c.ns, Name: claim},
		PersistentVolumeSource: corev1.PersistentVolumeSource{NFS: &corev1.NFSVolumeSource{Server: "nas", Path: "/media"}}}}
	pvc := &corev1.PersistentVolumeClaim{ObjectMeta: metav1.ObjectMeta{Name: claim, Namespace: c.ns,
		Annotations: map[string]string{"pv.kubernetes.io/bind-completed": "yes"}},
		Spec: corev1.PersistentVolumeClaimSpec{AccessModes: modes, VolumeName: c.ns + "-" + claim, StorageClassName: new(""),
			Resources: corev1.VolumeResourceRequirements{Requests: size}}}
	c.create(pvc)
	pv.Spec.ClaimRef.UID = pvc.UID
	c.create(pv)
	pvc.Status.Phase, pv.Status.Phase = corev1.ClaimBound, corev1.VolumeBound
	c.must(c.Status().Update(c.ctx, pvc))
	c.must(c.Status().Update(c.ctx, pv))
}

func (c *cluster) node(name string) {
	c.Helper()
	n := &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: name, Labels: map[string]string{corev1.LabelHostname: name}}}
	c.create(n)
	n.Spec.Taints = nil // the API server marks new nodes as not ready
	c.must(c.Update(c.ctx, n))
	// Large enough for several conversions, so that resources alone would
	// not keep them apart.
	n.Status.Allocatable = corev1.ResourceList{
		corev1.ResourceCPU: resource.MustParse("100"), corev1.ResourceMemory: resource.MustParse("500Gi"),
		corev1.ResourceEphemeralStorage: resource.MustParse("9Ti"), corev1.ResourcePods: resource.MustParse("100"),
	}
	n.Status.Capacity = n.Status.Allocatable
	n.Status.Conditions = []corev1.NodeCondition{{Type: corev1.NodeReady, Status: corev1.ConditionTrue}}
	c.must(c.Status().Update(c.ctx, n))
}

func (c *cluster) must(err error) {
	c.Helper()
	if err != nil {
		c.Fatal(err)
	}
}

func (c *cluster) eventually(what string, check func() (bool, string)) {
	c.Helper()
	deadline := time.Now().Add(40 * time.Second)
	for {
		ok, state := check()
		if ok {
			return
		}
		if time.Now().After(deadline) {
			c.Fatalf("timed out: %s\n%s", what, state)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func (c *cluster) library(name string, priority int32) {
	c.Helper()
	data, err := os.ReadFile("../../profiles/" + name + "-h265.yaml")
	c.must(err)
	var p v1alpha1.TranscodeProfile
	c.must(yaml.UnmarshalStrict(data, &p))
	p.Namespace = c.ns
	c.create(&p)
	c.create(&v1alpha1.MediaLibrary{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: c.ns}, Spec: v1alpha1.MediaLibrarySpec{
		ProfileRef: v1alpha1.ProfileRef{Name: p.Name}, InputPath: name + "/in", OutputPath: name + "/out", StagingPath: name + "/.staging",
		Trash:      v1alpha1.TrashSpec{Path: name + "/.trash", Retention: metav1.Duration{Duration: time.Hour}},
		Extensions: []string{"mkv", "mp4"}, Priority: priority, ScanInterval: metav1.Duration{Duration: time.Millisecond},
	}})
}

// file appears complete and with its age. Otherwise a scan in between would
// see two versions, and the operator would rightly handle both.
func (c *cluster) file(path string, age time.Duration) string {
	c.Helper()
	p := filepath.Join(c.media, path)
	c.must(os.MkdirAll(filepath.Dir(p), 0o755))
	hidden := p + ".part" // not one of the extensions
	c.must(os.WriteFile(hidden, []byte(path), 0o644))
	at := time.Now().Add(-age)
	c.must(os.Chtimes(hidden, at, at))
	c.must(os.Rename(hidden, p))
	return p
}

// bySource returns Transcodes keyed by file name.
func (c *cluster) bySource() map[string]v1alpha1.Transcode {
	var l v1alpha1.TranscodeList
	c.must(c.List(c.ctx, &l, client.InNamespace(c.ns)))
	out := map[string]v1alpha1.Transcode{}
	for _, t := range l.Items {
		out[t.Spec.Source] = t
	}
	return out
}

func (c *cluster) phases() string {
	var parts []string
	for s, t := range c.bySource() {
		parts = append(parts, s+"="+string(t.Status.Phase))
	}
	slices.Sort(parts)
	return strings.Join(parts, " ")
}

func (c *cluster) wantPhases(want string) {
	c.Helper()
	c.eventually("phases "+want, func() (bool, string) { got := c.phases(); return got == want, "got    " + got })
}

func (c *cluster) pods() []corev1.Pod {
	var l corev1.PodList
	c.must(c.List(c.ctx, &l, client.InNamespace(c.ns), client.MatchingLabels(encoderLabels())))
	return l.Items
}

// pod waits for the active, scheduled pod of a file and marks it running.
func (c *cluster) pod(source string) *corev1.Pod {
	c.Helper()
	return c.podOfJob(source, func() string { return c.bySource()[source].Name })
}

func (c *cluster) podOfJob(what string, job func() string) *corev1.Pod {
	c.Helper()
	var found *corev1.Pod
	c.eventually("a running pod for "+what, func() (bool, string) {
		name := job()
		for _, p := range c.pods() {
			if p.Labels[batchv1.JobNameLabel] == name && p.Spec.NodeName != "" && p.DeletionTimestamp.IsZero() &&
				(p.Status.Phase == corev1.PodPending || p.Status.Phase == corev1.PodRunning) {
				found = &p
				return true, ""
			}
		}
		return false, c.phases()
	})
	found.Status.Phase = corev1.PodRunning
	found.Status.PodIP, found.Status.PodIPs = "10.0.0.1", []corev1.PodIP{{IP: "10.0.0.1"}}
	c.must(c.Status().Update(c.ctx, found))
	return found
}

func (c *cluster) end(p *corev1.Pod, exit int32, report convert.Report, conditions ...corev1.PodCondition) {
	c.Helper()
	msg, err := json.Marshal(report)
	c.must(err)
	p.Status.Phase = corev1.PodSucceeded
	if exit != 0 {
		p.Status.Phase = corev1.PodFailed
	}
	p.Status.Conditions = append(p.Status.Conditions, conditions...)
	p.Status.ContainerStatuses = []corev1.ContainerStatus{{Name: containerName, State: corev1.ContainerState{
		Terminated: &corev1.ContainerStateTerminated{ExitCode: exit, Message: string(msg)}}}}
	c.must(c.Status().Update(c.ctx, p))
}

var success = convert.Report{Result: &convert.Result{Action: "converted", Output: "x.mkv", OutputBytes: 1, SavedPercent: 61.7,
	SourceVideo: "h264 1920x1080", OutputVideo: "hevc 1920x1080", Seconds: 3600.4, Frames: 34000, AverageFPS: 9.6,
	CRF: 23, VMAF: &convert.Score{Mean: 95.12, Low: 88.36}}}

// removeTerminating finishes what a kubelet would do for deleted pods.
func (c *cluster) removeTerminating() {
	for _, p := range c.pods() {
		if !p.DeletionTimestamp.IsZero() {
			_ = c.Delete(c.ctx, &p, client.GracePeriodSeconds(0))
		}
	}
}

func TestQueue(t *testing.T) {
	t.Parallel()
	c := startCluster(t, "queue")
	for i := 1; i <= 4; i++ {
		c.file(fmt.Sprintf("anime/in/ep%d.mkv", i), time.Duration(100-i)*time.Hour)
	}
	c.file("gameplay/in/game.mp4", 9999*time.Hour) // oldest, but lower priority
	// Create gameplay last, or it would rightly get a node before anime exists.
	c.library("anime", 10)
	c.wantPhases("ep1.mkv=Running ep2.mkv=Running ep3.mkv=Running ep4.mkv=Pending")
	c.library("gameplay", 0)

	t.Log("three run on three different workers, the rest waits")
	c.wantPhases("ep1.mkv=Running ep2.mkv=Running ep3.mkv=Running ep4.mkv=Pending game.mp4=Pending")
	var nodes []string
	for _, f := range []string{"ep1.mkv", "ep2.mkv", "ep3.mkv"} {
		nodes = append(nodes, c.pod(f).Spec.NodeName)
	}
	slices.Sort(nodes)
	if !slices.Equal(nodes, []string{c.worker(1), c.worker(2), c.worker(3)}) {
		t.Fatalf("nodes: %v", nodes)
	}

	t.Log("the scheduler refuses a second conversion per node, even without the queue")
	rogue := batchv1.Job{}
	c.must(c.Get(c.ctx, client.ObjectKey{Namespace: c.ns, Name: c.bySource()["ep1.mkv"].Name}, &rogue))
	extra := &batchv1.Job{ObjectMeta: metav1.ObjectMeta{Name: "rogue", Namespace: c.ns}, Spec: rogue.Spec}
	extra.Spec.Selector, extra.Spec.Template.Labels = nil, encoderLabels()
	c.create(extra)
	c.eventually("the rogue pod is unschedulable", func() (bool, string) {
		for _, p := range c.pods() {
			if p.Labels[batchv1.JobNameLabel] != "rogue" {
				continue
			}
			for _, cond := range p.Status.Conditions {
				if cond.Type == corev1.PodScheduled && cond.Reason == corev1.PodReasonUnschedulable {
					return strings.Contains(cond.Message, "3 node(s) didn't match pod anti-affinity rules"), cond.Message
				}
			}
			return false, fmt.Sprintf("on node %q: %v", p.Spec.NodeName, p.Status.Conditions)
		}
		return false, "no pod"
	})
	c.must(c.Delete(c.ctx, extra, client.PropagationPolicy(metav1.DeletePropagationBackground)))
	c.eventually("rogue is gone", func() (bool, string) {
		c.removeTerminating()
		return !slices.ContainsFunc(c.pods(), func(p corev1.Pod) bool { return p.Labels[batchv1.JobNameLabel] == "rogue" }), ""
	})

	t.Log("progress is shown")
	c.eventually("42%", func() (bool, string) {
		s := c.bySource()["ep1.mkv"].Status
		return s.ProgressPercent == 42 && s.Stage == "Encoding" && s.FPS == 9 && s.Speed == "0.39x" && s.Remaining != nil &&
			s.Remaining.Duration.String() == "1h2m5s" && strings.HasPrefix(s.Node, "queue-worker"), fmt.Sprintf("%+v", s)
	})

	t.Log("a success frees the node for the next anime file, then gameplay")
	c.end(c.pod("ep1.mkv"), 0, success)
	c.wantPhases("ep1.mkv=Succeeded ep2.mkv=Running ep3.mkv=Running ep4.mkv=Running game.mp4=Pending")
	if s := c.bySource()["ep1.mkv"].Status; s.SavedPercent != 61 || s.File != "ep1.mkv" || s.CRF != 23 || s.VMAF != "95.1" || s.VMAFLow != "88.4" || s.Output != "x.mkv" || s.CompletionTime == nil ||
		s.SourceVideo != "h264 1920x1080" || s.OutputVideo != "hevc 1920x1080" || s.AverageFPS != 10 || s.Frames != 34000 ||
		s.Duration == nil || s.Duration.Duration != time.Hour {
		t.Errorf("%+v", s)
	} else if s.TranscodeProgress != (v1alpha1.TranscodeProgress{ProgressPercent: 100}) {
		t.Errorf("a finished file still shows live values: %+v", s.TranscodeProgress)
	}

	t.Log("a cordoned worker gets nothing new; removed and replaced files leave the queue")
	c.end(c.pod("ep2.mkv"), 0, success)
	c.wantPhases("ep1.mkv=Succeeded ep2.mkv=Succeeded ep3.mkv=Running ep4.mkv=Running game.mp4=Running")
	c.end(c.pod("ep4.mkv"), 0, success)
	var worker corev1.Node
	free := ""
	for _, n := range []string{c.worker(1), c.worker(2), c.worker(3)} {
		if c.pod("ep3.mkv").Spec.NodeName != n && c.pod("game.mp4").Spec.NodeName != n {
			free = n
		}
	}
	c.must(c.Get(c.ctx, client.ObjectKey{Name: free}, &worker))
	worker.Spec.Unschedulable = true
	c.must(c.Update(c.ctx, &worker))
	gone := c.file("anime/in/gone.mkv", time.Hour)
	odd := "odd $(HOME) 'name'.mkv"
	c.file("anime/in/"+odd, 2*time.Hour)
	c.wantPhases("ep1.mkv=Succeeded ep2.mkv=Succeeded ep3.mkv=Running ep4.mkv=Succeeded game.mp4=Running gone.mkv=Pending " + odd + "=Pending")
	old := c.bySource()[odd].Name
	c.must(os.Remove(gone))
	c.file("anime/in/"+odd, time.Minute) // replaced
	c.eventually("the queue follows the folder", func() (bool, string) {
		all := c.bySource()
		_, there := all["gone.mkv"]
		return !there && all[odd].Name != old && all[odd].Status.Phase == v1alpha1.PhasePending, c.phases()
	})

	t.Log("uncordon: the waiting file starts")
	c.must(c.Get(c.ctx, client.ObjectKey{Name: free}, &worker))
	worker.Spec.Unschedulable = false
	c.must(c.Update(c.ctx, &worker))
	// If the removed file had just been started, its pod still holds the node
	// until the kubelet, here the test, has ended it.
	c.eventually("a pod for the waiting file", func() (bool, string) {
		c.removeTerminating()
		name := c.bySource()[odd].Name
		return slices.ContainsFunc(c.pods(), func(p corev1.Pod) bool { return p.Labels[batchv1.JobNameLabel] == name }), c.phases()
	})
	if got := c.pod(odd).Spec.NodeName; got != free {
		t.Errorf("runs on %s, want %s", got, free)
	}
}

func TestWaitingForANodeIsNotRunning(t *testing.T) {
	t.Parallel()
	c := startCluster(t, "waiting")
	// Other pods use the workers. The queue does not know that, the scheduler does.
	var others []*corev1.Pod
	for i := 1; i <= 3; i++ {
		p := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "busy-" + c.worker(i), Namespace: "default"}, Spec: corev1.PodSpec{
			NodeName: c.worker(i), Containers: []corev1.Container{{Name: "busy", Image: "busy", Resources: corev1.ResourceRequirements{
				Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("96")}}}}}}
		c.create(p)
		others = append(others, p)
	}
	c.file("anime/in/ep1.mkv", time.Hour)
	c.library("anime", 0)
	c.eventually("pending, with the scheduler's reason", func() (bool, string) {
		s := c.bySource()["ep1.mkv"].Status
		return s.Phase == v1alpha1.PhasePending && s.StartTime != nil && strings.Contains(s.Message, "Insufficient cpu"), fmt.Sprintf("%+v", s)
	})
	for _, p := range others {
		c.must(c.Delete(c.ctx, p, client.GracePeriodSeconds(0)))
	}
	c.wantPhases("ep1.mkv=Running")
}

func TestResourcesOfTheProfile(t *testing.T) {
	t.Parallel()
	c := startCluster(t, "resources")
	c.library("anime", 10)
	var p v1alpha1.TranscodeProfile
	c.must(c.Get(c.ctx, client.ObjectKey{Namespace: c.ns, Name: "anime-h265"}, &p))
	before := p.DeepCopy()
	p.Spec.Resources.Requests = v1alpha1.ResourceAmounts{CPU: new(resource.MustParse("7")), Memory: new(resource.MustParse("600Gi"))}
	p.Spec.Resources.Limits.CPU = new(resource.MustParse("9"))
	c.must(c.Patch(c.ctx, &p, client.MergeFrom(before)))

	t.Log("no worker has the memory: the status says so")
	c.file("anime/in/ep1.mkv", 3*time.Hour)
	c.file("anime/in/ep2.mkv", 2*time.Hour)
	c.eventually("pending, with the reason", func() (bool, string) {
		s := c.bySource()["ep1.mkv"].Status
		return s.Phase == v1alpha1.PhasePending && strings.Contains(s.Message, "needs 600.00 GiB of memory"), fmt.Sprintf("%+v", s)
	})

	time.Sleep(3 * minScanInterval)
	if n := len(c.pods()); n != 0 {
		t.Errorf("%d pods for files that fit nowhere", n)
	}

	t.Log("one worker gets more memory and runs one of them")
	var n corev1.Node
	c.must(c.Get(c.ctx, client.ObjectKey{Name: c.worker(2)}, &n))
	old := n.DeepCopy()
	n.Status.Allocatable[corev1.ResourceMemory] = resource.MustParse("900Gi")
	c.must(c.Status().Patch(c.ctx, &n, client.MergeFrom(old)))
	c.wantPhases("ep1.mkv=Running ep2.mkv=Pending")
	pod := c.pod("ep1.mkv")
	r := pod.Spec.Containers[0].Resources
	if pod.Spec.NodeName != c.worker(2) || r.Requests.Cpu().String() != "7" || r.Limits.Cpu().String() != "9" ||
		r.Requests.Memory().String() != "600Gi" || r.Limits.Memory().String() != "600Gi" {
		t.Errorf("on %s with %+v", pod.Spec.NodeName, r)
	}

	t.Log("the next one waits for that worker, but a file that needs less does not")
	c.file("gameplay/in/game.mp4", time.Hour)
	c.library("gameplay", 0)
	c.wantPhases("ep1.mkv=Running ep2.mkv=Pending game.mp4=Running")
	if n := len(c.pods()); n != 2 {
		t.Errorf("%d pods, want none for ep2", n)
	}
	c.end(pod, 0, success)
	c.wantPhases("ep1.mkv=Succeeded ep2.mkv=Running game.mp4=Running")
	if got := c.pod("ep2.mkv").Spec.NodeName; got != c.worker(2) {
		t.Errorf("ep2 runs on %s", got)
	}
}

func TestLibraryProblemsAreReported(t *testing.T) {
	t.Parallel()
	c := startCluster(t, "problems")
	lib := &v1alpha1.MediaLibrary{ObjectMeta: metav1.ObjectMeta{Name: "x", Namespace: c.ns}, Spec: v1alpha1.MediaLibrarySpec{
		ProfileRef: v1alpha1.ProfileRef{Name: "nope"}, InputPath: "in", OutputPath: "out", StagingPath: "out/.staging",
		Trash: v1alpha1.TrashSpec{Path: ".trash"}, Extensions: []string{"mkv"}}}
	c.create(lib)
	want := func(reason string, ready metav1.ConditionStatus) {
		t.Helper()
		c.eventually(reason, func() (bool, string) {
			c.must(c.Get(c.ctx, client.ObjectKeyFromObject(lib), lib))
			cond := meta.FindStatusCondition(lib.Status.Conditions, v1alpha1.ConditionReady)
			return cond != nil && cond.Reason == reason && cond.Status == ready, fmt.Sprintf("%+v", lib.Status)
		})
	}
	want("InvalidPaths", metav1.ConditionFalse)
	lib.Spec.StagingPath = ".staging"
	c.must(c.Update(c.ctx, lib))
	want("ProfileNotFound", metav1.ConditionFalse)
	lib.Spec.ProfileRef.Name = "anime-h265"
	c.must(c.Update(c.ctx, lib))
	c.library("anime", 0)
	want("ScanFailed", metav1.ConditionFalse) // the folder does not exist
	c.file("in/a.mkv", time.Hour)
	want("Scanning", metav1.ConditionTrue)
	lib.Spec.Exclude = []string{"[a"}
	c.must(c.Update(c.ctx, lib))
	want("InvalidExclude", metav1.ConditionFalse)
	lib.Spec.Exclude = []string{"/a"}
	if err := c.Update(c.ctx, lib); !apierrors.IsInvalid(err) {
		t.Errorf("a pattern that starts with a slash: %v", err)
	}
	c.must(c.Get(c.ctx, client.ObjectKeyFromObject(lib), lib))
	lib.Spec.Exclude = nil
	lib.Spec.Suspend = true
	c.must(c.Update(c.ctx, lib))
	want("Suspended", metav1.ConditionTrue) // on purpose, so not a problem
}

func TestFailuresAndRetries(t *testing.T) {
	t.Parallel()
	c := startCluster(t, "failures")
	for i := 2; i <= 4; i++ {
		c.file(fmt.Sprintf("anime/in/ep%d.mkv", i), time.Hour)
	}
	c.library("anime", 0)

	t.Log("a permanent failure is not retried, and scanning does not queue it again")
	c.end(c.pod("ep2.mkv"), 10, convert.Report{Error: "damaged input", Permanent: true})
	c.wantPhases("ep2.mkv=Failed ep3.mkv=Running ep4.mkv=Running")
	if s := c.bySource()["ep2.mkv"].Status; s.Message != "damaged input" {
		t.Errorf("%+v", s)
	}
	time.Sleep(5 * minScanInterval)
	c.wantPhases("ep2.mkv=Failed ep3.mkv=Running ep4.mkv=Running")

	t.Log("a temporary failure is retried, then given up")
	c.end(c.pod("ep4.mkv"), 1, convert.Report{Error: "disk full"})
	c.end(c.pod("ep4.mkv"), 1, convert.Report{Error: "disk still full"})
	c.wantPhases("ep2.mkv=Failed ep3.mkv=Running ep4.mkv=Failed")
	if s := c.bySource()["ep4.mkv"].Status; s.Message != "disk still full" {
		t.Errorf("%+v", s)
	}

	t.Log("retry by annotation")
	tr := c.bySource()["ep4.mkv"]
	patch := client.MergeFrom(tr.DeepCopy())
	tr.Annotations = map[string]string{v1alpha1.RetryAnnotation: "now"}
	c.must(c.Patch(c.ctx, &tr, patch))
	c.end(c.pod("ep4.mkv"), 0, success)
	c.wantPhases("ep2.mkv=Failed ep3.mkv=Running ep4.mkv=Succeeded")
	if _, left := c.bySource()["ep4.mkv"].Annotations[v1alpha1.RetryAnnotation]; left {
		t.Error("the annotation was not removed")
	}
}

func TestSuspend(t *testing.T) {
	t.Parallel()
	c := startCluster(t, "suspend")
	c.file("gameplay/in/game.mp4", time.Hour)
	c.library("gameplay", 0)

	t.Log("suspending stops the pod before anything else may start, resuming starts again")
	suspend := func(on bool) {
		tr := c.bySource()["game.mp4"]
		patch := client.MergeFrom(tr.DeepCopy())
		tr.Spec.Suspend = on
		c.must(c.Patch(c.ctx, &tr, patch))
	}
	running := c.pod("game.mp4")
	suspend(true)
	c.eventually("the pod is told to stop", func() (bool, string) {
		var p corev1.Pod
		return c.Get(c.ctx, client.ObjectKeyFromObject(running), &p) == nil && !p.DeletionTimestamp.IsZero(), ""
	})
	c.eventually("shown as running and stopping while the pod still exists", func() (bool, string) {
		s := c.bySource()["game.mp4"].Status
		return s.Phase == v1alpha1.PhaseRunning && s.Message == "stopping", fmt.Sprintf("%+v", s)
	})
	c.eventually("suspended", func() (bool, string) {
		c.removeTerminating()
		return c.bySource()["game.mp4"].Status.Phase == v1alpha1.PhaseSuspended, c.phases()
	})
	suspend(false)
	c.pod("game.mp4")
}

func TestReportMode(t *testing.T) {
	t.Parallel()
	c := startCluster(t, "report")
	setMode := func(m v1alpha1.LibraryMode) {
		var lib v1alpha1.MediaLibrary
		c.must(c.Get(c.ctx, client.ObjectKey{Namespace: c.ns, Name: "anime"}, &lib))
		patch := client.MergeFrom(lib.DeepCopy())
		lib.Spec.Mode = m
		c.must(c.Patch(c.ctx, &lib, patch))
	}
	readOnly := func(p *corev1.Pod) bool {
		return slices.Contains(p.Spec.Containers[0].Args, "--dry-run") && p.Spec.Containers[0].VolumeMounts[0].ReadOnly
	}
	c.file("anime/in/started.mkv", time.Hour)
	c.library("anime", 0)

	t.Log("a conversion that already runs is not turned into a report")
	started := c.pod("started.mkv")
	c.wantPhases("started.mkv=Running")
	setMode(v1alpha1.ModeReport)
	c.file("anime/in/good.mkv", time.Hour)
	c.file("anime/in/hdr.mkv", time.Hour)
	good, hdr := c.pod("good.mkv"), c.pod("hdr.mkv")
	if readOnly(started) || !readOnly(good) || !readOnly(hdr) {
		t.Fatal("wrong kind of job")
	}

	t.Log("reports are shown and stay")
	c.end(good, 0, convert.Report{Preview: &convert.Preview{Action: convert.PreviewConvert, Output: "good.mkv",
		SourceVideo: "h264 1920x1080", OutputVideo: "hevc 1920x1080", Dropped: []string{"#2 audio aac eng 2ch: language not in the profile"}}})
	c.end(hdr, 0, convert.Report{Preview: &convert.Preview{Action: convert.PreviewRefuse, Reason: "the video is HDR10"}})
	c.wantPhases("good.mkv=Reported hdr.mkv=Reported started.mkv=Running")
	all := c.bySource()
	if s := all["good.mkv"].Status; s.StartTime != nil || s.Action != "convert" || s.OutputVideo != "hevc 1920x1080" || len(s.Dropped) != 1 ||
		s.Message != "would be converted, without 1 of its tracks" {
		t.Errorf("%+v", s)
	}
	if s := all["hdr.mkv"].Status; s.Action != "refuse" || s.Message != "would be refused: the video is HDR10" {
		t.Errorf("%+v", s)
	}

	t.Log("a conversion that failed is not judged by a report, because its original may be in the trash")
	c.end(started, 10, convert.Report{Error: "damaged", Permanent: true})
	c.wantPhases("good.mkv=Reported hdr.mkv=Reported started.mkv=Failed")
	tr := c.bySource()["started.mkv"]
	patch := client.MergeFrom(tr.DeepCopy())
	tr.Annotations = map[string]string{v1alpha1.RetryAnnotation: "now"}
	c.must(c.Patch(c.ctx, &tr, patch))
	c.eventually("it waits and says why", func() (bool, string) {
		s := c.bySource()["started.mkv"].Status
		return s.Phase == v1alpha1.PhasePending && strings.Contains(s.Message, "already started"), fmt.Sprintf("%+v", s)
	})
	time.Sleep(5 * minScanInterval)
	c.wantPhases("good.mkv=Reported hdr.mkv=Reported started.mkv=Pending")

	t.Log("the switch to Convert queues everything")
	setMode(v1alpha1.ModeConvert)
	for _, f := range []string{"good.mkv", "hdr.mkv", "started.mkv"} {
		if p := c.pod(f); readOnly(p) {
			t.Errorf("%s is still only reported", f)
		}
	}
	c.wantPhases("good.mkv=Running hdr.mkv=Running started.mkv=Running")
}

func TestDrainedNode(t *testing.T) {
	t.Parallel()
	c := startCluster(t, "drain")
	c.file("anime/in/ep3.mkv", time.Hour)
	c.library("anime", 0)

	t.Log("a drained node does not count as a failure, however often it happens")
	for range 2 { // more often than the one allowed retry
		first := c.pod("ep3.mkv")
		c.end(first, 1, convert.Report{Error: "context canceled"},
			corev1.PodCondition{Type: corev1.DisruptionTarget, Status: corev1.ConditionTrue, Reason: "EvictionByEvictionAPI"})
		c.eventually("a new pod", func() (bool, string) { return c.pod("ep3.mkv").UID != first.UID, "" })
	}
}

// runProgram starts the real binary with the arguments from the shipped
// Deployment, instead of the controllers inside the test.
func (c *cluster) runProgram(p *controlPlane) {
	c.Helper()
	data, err := os.ReadFile("../../config/default/deployment.yaml")
	c.must(err)
	var d appsv1.Deployment
	c.must(yaml.UnmarshalStrict(data, &d))
	pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "operator-pod", Namespace: c.ns}, Spec: d.Spec.Template.Spec}
	pod.Spec.ImagePullSecrets = []corev1.LocalObjectReference{{Name: "registry-login"}}
	pod.Spec.Containers[0].Image = "registry/ffkube/operator:v7" // as if changed by Flux
	c.create(pod)

	user, err := p.env.AddUser(envtest.User{Name: "system:serviceaccount:" + c.ns + ":ffkube"}, nil)
	c.must(err)
	kubeconfig, err := user.KubeConfig()
	c.must(err)
	dir := c.TempDir()
	c.must(os.WriteFile(dir+"/kubeconfig", kubeconfig, 0o600))
	out, err := exec.Command("go", "build", "-o", dir+"/ffkube-operator", "../../cmd/ffkube-operator").CombinedOutput()
	if err != nil {
		c.Fatalf("%v: %s", err, out)
	}
	args := append(slices.Clone(d.Spec.Template.Spec.Containers[0].Args),
		"--media-root="+c.media, "--nodes="+strings.Join(c.opts.Nodes, ","), "--metrics-addr=127.0.0.1:18080", "--probe-addr=127.0.0.1:18081")
	cmd := exec.Command(dir+"/ffkube-operator", args...)
	cmd.Env = append(os.Environ(), "KUBECONFIG="+dir+"/kubeconfig", "POD_NAMESPACE="+c.ns, "POD_NAME="+pod.Name)
	var log bytes.Buffer
	cmd.Stdout, cmd.Stderr = &log, &log
	c.must(cmd.Start())
	c.Cleanup(func() {
		_ = cmd.Process.Signal(syscall.SIGTERM)
		if err := cmd.Wait(); err != nil {
			c.Errorf("the operator did not stop cleanly: %v", err)
		}
		lease := c.lease(context.Background()) // the test's own context has ended
		if h := lease.Spec.HolderIdentity; h == nil || *h != "" {
			c.Error("the leader lock was not released, so an update waits until it expires")
		}
		if c.Failed() || strings.Contains(log.String(), "forbidden") {
			c.Errorf("operator log:\n%s", log.String())
		}
	})
}

func (c *cluster) lease(ctx context.Context) *coordinationv1.Lease {
	c.Helper()
	var l coordinationv1.Lease
	if err := c.Get(ctx, client.ObjectKey{Namespace: c.ns, Name: "ffkube"}, &l); err != nil {
		c.Error(err)
	}
	return &l
}

func TestProgramWithShippedDeployment(t *testing.T) {
	t.Parallel()
	c := start(t, "program", true)
	c.must(client.IgnoreAlreadyExists(c.Create(c.ctx, &schedulingv1.PriorityClass{
		ObjectMeta: metav1.ObjectMeta{Name: "ffkube-transcode"}, Value: -100, PreemptionPolicy: new(corev1.PreemptNever)})))
	c.file("anime/in/ep.mkv", time.Hour)
	c.library("anime", 0)
	p := c.pod("ep.mkv")
	if got := p.Spec.Containers[0].Image; got != "registry/ffkube/converter:v7" {
		t.Errorf("image %s", got)
	}
	if s := p.Spec.ImagePullSecrets; len(s) != 1 || s[0].Name != "registry-login" {
		t.Errorf("pull secrets %v", s)
	}
	r := p.Spec.Containers[0].Resources
	if _, limited := r.Limits[corev1.ResourceCPU]; limited || r.Requests.Cpu().Cmp(resource.MustParse("100m")) != 0 {
		t.Errorf("a conversion must start on any node and use all idle CPU by default, got %+v", r)
	}
	c.end(p, 0, success)
	c.wantPhases("ep.mkv=Succeeded")
	if s := ptr.Deref(c.lease(c.ctx).Spec.LeaseDurationSeconds, 0); s != 60 {
		t.Errorf("the leader lock lasts %d seconds, want 60 to survive a slow API server", s)
	}
	c.eventually("metrics and health", func() (bool, string) {
		resp, err := http.Get("http://127.0.0.1:18080/metrics")
		if err != nil {
			return false, err.Error()
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		health, err := http.Get("http://127.0.0.1:18081/healthz")
		if err != nil {
			return false, err.Error()
		}
		health.Body.Close()
		return health.StatusCode == 200 && strings.Contains(string(body), `ffkube_transcodes{library="anime",phase="Succeeded"} 1`) &&
			strings.Contains(string(body), `ffkube_transcodes_finished_total{library="anime",phase="Succeeded"} 1`) &&
			strings.Contains(string(body), `ffkube_library_files{action="converted",library="anime"} 1`) &&
			strings.Contains(string(body), `ffkube_transcode_frames_total{library="anime",worker="`), "missing metrics"
	})
	c.eventually("statistics, and an entry that is marked as counted", func() (bool, string) {
		var lib v1alpha1.MediaLibrary
		c.must(c.Get(c.ctx, client.ObjectKey{Namespace: c.ns, Name: "anime"}, &lib))
		s, tr := lib.Status.Statistics, c.bySource()["ep.mkv"]
		_, marked := tr.Annotations[v1alpha1.CountedAnnotation]
		return marked && s.ConvertedFiles == 1 && s.SourceBytes == tr.Spec.SourceBytes && s.OutputBytes == tr.Status.OutputBytes &&
			s.Saved != "" && len(s.Counting) == 0, fmt.Sprintf("%+v %v", s, tr.Annotations)
	})
	c.eventually("an event", func() (bool, string) {
		var l eventsv1.EventList
		c.must(c.List(c.ctx, &l, client.InNamespace(c.ns)))
		return slices.ContainsFunc(l.Items, func(e eventsv1.Event) bool { return e.Reason == "Succeeded" }), fmt.Sprint(len(l.Items))
	})
}

func TestDeletedWhileRunning(t *testing.T) {
	t.Parallel()
	c := startCluster(t, "deleted")
	c.file("anime/in/ep.mkv", time.Hour)
	huge := c.file("anime/in/huge.mkv", 2*time.Hour)
	c.must(os.Truncate(huge, 10<<40)) // sparse, larger than any worker
	c.library("anime", 0)
	first := c.pod("ep.mkv")

	t.Log("a file no worker can hold waits with an explanation and takes no place")
	c.eventually("an explanation", func() (bool, string) {
		s := c.bySource()["huge.mkv"].Status
		return s.Phase == v1alpha1.PhasePending && strings.Contains(s.Message, "local disk"), fmt.Sprintf("%+v", s)
	})

	t.Log("while the old pod still stops, no second one may start")
	tr := c.bySource()["ep.mkv"]
	c.must(c.Delete(c.ctx, &tr))
	c.eventually("the pod is told to stop", func() (bool, string) {
		var p corev1.Pod
		return c.Get(c.ctx, client.ObjectKeyFromObject(first), &p) == nil && !p.DeletionTimestamp.IsZero(), ""
	})
	time.Sleep(10 * minScanInterval)
	if n := len(c.pods()); n != 1 {
		t.Errorf("%d pods for one file", n)
	}
	c.removeTerminating()
	c.eventually("queued again as a new object", func() (bool, string) {
		n := c.bySource()["ep.mkv"]
		return n.UID != "" && n.UID != tr.UID, c.phases()
	})
	if second := c.pod("ep.mkv"); second.UID == first.UID {
		t.Error("same pod")
	}
}

// Both files would become ep.mkv.
func TestFilesWithTheSameResult(t *testing.T) {
	t.Parallel()
	c := startCluster(t, "same-result")
	cordon := func(off bool) {
		for i := 1; i <= 3; i++ {
			var n corev1.Node
			c.must(c.Get(c.ctx, client.ObjectKey{Name: c.worker(i)}, &n))
			patch := client.MergeFrom(n.DeepCopy())
			n.Spec.Unschedulable = off
			c.must(c.Patch(c.ctx, &n, patch))
		}
	}
	cordon(true) // so that all three wait before the first one starts
	c.file("gameplay/in/show/ep.mp4", 2*time.Hour)
	c.file("gameplay/in/show/ep.mkv", time.Hour)
	c.file("gameplay/in/show/other.mkv", time.Minute*30)
	c.library("gameplay", 0)
	c.wantPhases("show/ep.mkv=Pending show/ep.mp4=Pending show/other.mkv=Pending")

	t.Log("only one of them starts, and a file with another name is not held up")
	cordon(false)
	c.pod("show/other.mkv")
	// Usually the older mp4, unless the operator heard of the cordon too late.
	starts, waits := "show/ep.mp4", "show/ep.mkv"
	c.eventually("one of the two has started", func() (bool, string) {
		if c.bySource()[waits].Status.StartTime != nil {
			starts, waits = waits, starts
		}
		return c.bySource()[starts].Status.StartTime != nil, c.phases()
	})
	first := c.pod(starts)
	if n := len(c.pods()); n != 2 {
		t.Errorf("%d pods", n)
	}

	t.Log("the other says why it waits")
	waiting := c.bySource()[waits]
	patch := client.MergeFrom(waiting.DeepCopy())
	waiting.Annotations = map[string]string{"test": "look again"} // it would take up to a minute
	c.must(c.Patch(c.ctx, &waiting, patch))
	c.eventually("the second one explains why it waits", func() (bool, string) {
		s := c.bySource()[waits].Status
		return s.Phase == v1alpha1.PhasePending && strings.Contains(s.Message, "waits for "+starts), fmt.Sprintf("%+v", s)
	})

	t.Log("it starts once the first is done")
	c.end(first, 0, convert.Report{Result: &convert.Result{Action: "converted", Output: "show/ep.mkv"}})
	c.pod(waits)
	c.eventually("the message is gone", func() (bool, string) {
		s := c.bySource()[waits].Status
		return !strings.Contains(s.Message, "waits for"), s.Message
	})
}
