package controller

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/Toastyice/ffkube/api/v1alpha1"
	"github.com/Toastyice/ffkube/internal/convert"
)

func TestReadyFolders(t *testing.T) {
	const held, failed, pending = v1alpha1.PhaseHeld, v1alpha1.PhaseFailed, v1alpha1.PhasePending
	type files map[string]v1alpha1.Phase
	for _, tc := range []struct {
		name  string
		files files
		found []string // on the share, but not queued
		lib   v1alpha1.MediaLibrarySpec
		want  string
	}{
		{name: "all are converted", files: files{"s/1.mkv": held, "s/2.mkv": held}, want: "s/1.mkv s/2.mkv"},
		{name: "one still waits", files: files{"s/1.mkv": held, "s/2.mkv": pending}},
		{name: "one has no phase yet", files: files{"s/1.mkv": held, "s/2.mkv": ""}},
		{name: "one runs", files: files{"s/1.mkv": held, "s/2.mkv": v1alpha1.PhaseRunning}},
		{name: "one is suspended", files: files{"s/1.mkv": held, "s/2.mkv": v1alpha1.PhaseSuspended}},
		{name: "one runs in a folder below", files: files{"s/1.mkv": held, "s/extra/2.mkv": v1alpha1.PhaseRunning}},
		{name: "one is still being copied", files: files{"s/1.mkv": held}, found: []string{"s/2.mkv"}},
		{name: "another folder is not ready", files: files{"s/1.mkv": held, "x/2.mkv": pending}, found: []string{"y/3.mkv", "4.mkv"}, want: "s/1.mkv"},
		{name: "a failure does not hold up the others", files: files{"s/1.mkv": held, "s/2.mkv": held, "s/3.mkv": failed}, want: "s/1.mkv s/2.mkv"},
		{name: "only one is left after a failure", files: files{"s/1.mkv": held, "s/2.mkv": failed}},
		{name: "a folder with one file", files: files{"s/1.mkv": held}, want: "s/1.mkv"},
		{name: "late, the others are published", files: files{"s/1.mkv": held, "s/2.mkv": v1alpha1.PhaseSucceeded}, want: "s/1.mkv"},
		{name: "one waits for the name of a held one", files: files{"s/1.mkv": held, "s/1.mp4": pending}, want: "s/1.mkv"},
		{name: "nothing is held", files: files{"s/1.mkv": failed}},
		{name: "the setting was changed", files: files{"s/1.mkv": held, "s/2.mkv": pending}, found: []string{"s/3.mkv"},
			lib: v1alpha1.MediaLibrarySpec{Publish: v1alpha1.PublishFile}, want: "s/1.mkv"},
		{name: "the library only reports", files: files{"s/1.mkv": held},
			lib: v1alpha1.MediaLibrarySpec{Publish: v1alpha1.PublishFolder, Mode: v1alpha1.ModeReport}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			lib := &v1alpha1.MediaLibrary{ObjectMeta: metav1.ObjectMeta{Name: "anime"}, Spec: tc.lib}
			if lib.Spec.Publish == "" {
				lib.Spec.Publish = v1alpha1.PublishFolder
			}
			var all []v1alpha1.Transcode
			var found []foundFile
			for source, phase := range tc.files {
				f := foundFile{Source: source}
				found = append(found, f)
				all = append(all, v1alpha1.Transcode{ObjectMeta: metav1.ObjectMeta{Name: f.name("anime")},
					Spec: v1alpha1.TranscodeSpec{Library: "anime", Source: source}, Status: v1alpha1.TranscodeStatus{Phase: phase}})
			}
			for _, source := range tc.found {
				found = append(found, foundFile{Source: source})
			}
			var got []string
			for _, folder := range readyFolders(lib, all, found) {
				for _, f := range folder {
					got = append(got, f.Spec.Source)
				}
			}
			if s := strings.Join(got, " "); s != tc.want {
				t.Errorf("got %q, want %q", s, tc.want)
			}
		})
	}
}

func (c *cluster) folderJobs() []batchv1.Job {
	var l batchv1.JobList
	c.must(c.List(c.ctx, &l, client.InNamespace(c.ns), client.HasLabels{labelFolder}))
	slices.SortFunc(l.Items, func(a, b batchv1.Job) int { return a.CreationTimestamp.Compare(b.CreationTimestamp.Time) })
	return l.Items
}

// folderPod waits for the pod of the n-th folder Job. It has no label of conversions.
func (c *cluster) folderPod(n int) *corev1.Pod {
	c.Helper()
	var pod *corev1.Pod
	c.eventually(fmt.Sprintf("a pod of folder job %d", n), func() (bool, string) {
		jobs := c.folderJobs()
		if len(jobs) < n {
			return false, fmt.Sprintf("%d jobs, %s", len(jobs), c.phases())
		}
		var l corev1.PodList
		c.must(c.List(c.ctx, &l, client.InNamespace(c.ns), client.MatchingLabels{batchv1.JobNameLabel: jobs[n-1].Name}))
		if len(l.Items) == 0 || l.Items[0].Spec.NodeName == "" {
			return false, fmt.Sprintf("%d pods", len(l.Items))
		}
		pod = &l.Items[0]
		return true, ""
	})
	return pod
}

func TestPublishFolder(t *testing.T) {
	t.Parallel()
	c := startCluster(t, "publish-folder")
	for i := 1; i <= 3; i++ {
		c.file(fmt.Sprintf("anime/in/show/ep%d.mkv", i), time.Duration(100-i)*time.Hour)
	}
	c.library("anime", 0)
	c.eventually("the library waits for folders", func() (bool, string) {
		var lib v1alpha1.MediaLibrary
		c.must(c.Get(c.ctx, client.ObjectKey{Namespace: c.ns, Name: "anime"}, &lib))
		if lib.Spec.Publish != v1alpha1.PublishFile {
			t.Fatalf("default: %q", lib.Spec.Publish)
		}
		return true, ""
	})
	// Jobs from before the change publish by themselves, so begin again.
	var lib v1alpha1.MediaLibrary
	c.must(c.Get(c.ctx, client.ObjectKey{Namespace: c.ns, Name: "anime"}, &lib))
	spec := lib.Spec
	c.must(c.Delete(c.ctx, &lib))
	c.eventually("everything of the first library is gone", func() (bool, string) {
		c.removeTerminating()
		return len(c.bySource()) == 0, c.phases()
	})
	spec.Publish = v1alpha1.PublishFolder
	c.create(&v1alpha1.MediaLibrary{ObjectMeta: metav1.ObjectMeta{Name: "anime", Namespace: c.ns}, Spec: spec})

	held := func(name string) convert.Report {
		return convert.Report{Result: &convert.Result{Action: "converted", Output: name, OutputBytes: 1, Held: true}}
	}
	t.Log("the first two are converted, and nothing is published")
	c.end(c.pod("show/ep1.mkv"), 0, held("show/ep1.mkv"))
	c.end(c.pod("show/ep2.mkv"), 0, held("show/ep2.mkv"))
	last := c.pod("show/ep3.mkv")
	c.wantPhases("show/ep1.mkv=Held show/ep2.mkv=Held show/ep3.mkv=Running")
	time.Sleep(5 * minScanInterval)
	if n := len(c.folderJobs()); n != 0 {
		t.Fatalf("%d folder jobs before the last file", n)
	}
	if m := c.bySource()["show/ep1.mkv"].Status.Message; !strings.Contains(m, "waits for show/ep") {
		t.Errorf("message %q", m)
	}

	t.Log("after the last one, a single Job publishes all three")
	c.end(last, 0, held("show/ep3.mkv"))
	pod := c.folderPod(1)
	args := pod.Spec.Containers[0].Args
	if got := args[len(args)-3:]; !slices.Equal(got, []string{"show/ep1.mkv", "show/ep2.mkv", "show/ep3.mkv"}) {
		t.Errorf("files %v", got)
	}
	time.Sleep(5 * minScanInterval)
	if n := len(c.folderJobs()); n != 1 {
		t.Errorf("%d folder jobs", n)
	}
	c.end(pod, 0, convert.Report{Folder: &convert.FolderResult{Failed: map[string]string{convert.FileKey("show/ep2.mkv"): "the name is taken"}}})
	c.wantPhases("show/ep1.mkv=Succeeded show/ep2.mkv=Failed show/ep3.mkv=Succeeded")
	if m := c.bySource()["show/ep2.mkv"].Status.Message; !strings.Contains(m, "the name is taken") {
		t.Errorf("message %q", m)
	}

	t.Log("a retry gets a new Job, although it is the same file")
	again := c.bySource()["show/ep2.mkv"]
	patch := client.MergeFrom(again.DeepCopy())
	again.Annotations = map[string]string{v1alpha1.RetryAnnotation: "1"}
	c.must(c.Patch(c.ctx, &again, patch))
	c.eventually("the old pod is gone", func() (bool, string) {
		c.removeTerminating()
		return c.bySource()["show/ep2.mkv"].Status.Phase != v1alpha1.PhaseFailed, c.phases()
	})
	c.end(c.pod("show/ep2.mkv"), 0, held("show/ep2.mkv"))
	c.end(c.folderPod(2), 0, convert.Report{Folder: &convert.FolderResult{}})
	c.wantPhases("show/ep1.mkv=Succeeded show/ep2.mkv=Succeeded show/ep3.mkv=Succeeded")
}
