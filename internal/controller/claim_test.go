package controller

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/yaml"

	"github.com/Toastyice/ffkube/api/v1alpha1"
)

// Two shares can have the same folders with files of the same name.
func TestLibrariesOnTwoShares(t *testing.T) {
	t.Parallel()
	c := startCluster(t, "claims")
	c.file("anime/in/a.mkv", time.Hour)
	other := filepath.Join(c.opts.ClaimsRoot, "nas2/anime/in")
	c.must(os.MkdirAll(other, 0o755))
	at := time.Now().Add(-time.Hour)
	c.must(os.WriteFile(filepath.Join(other, "a.mkv"), []byte("another film"), 0o644))
	c.must(os.Chtimes(filepath.Join(other, "a.mkv"), at, at))

	c.library("anime", 0)
	key := client.ObjectKey{Namespace: c.ns, Name: "anime"}
	var first v1alpha1.MediaLibrary
	c.must(c.Get(c.ctx, key, &first))
	second := &v1alpha1.MediaLibrary{Spec: *first.Spec.DeepCopy()}
	second.Name, second.Namespace, second.Spec.Claim = "second", c.ns, "nas2"
	c.create(second)

	t.Log("both files are converted at the same time, each on its own share")
	c.eventually("one pod for each share", func() (bool, string) {
		claims := map[string]string{} // by library
		for _, p := range c.pods() {
			for _, v := range p.Spec.Volumes {
				if v.PersistentVolumeClaim != nil && p.Spec.NodeName != "" {
					claims[p.Labels[labelLibrary]] = v.PersistentVolumeClaim.ClaimName
				}
			}
		}
		return len(claims) == 2 && claims["anime"] == "media" && claims["second"] == "nas2", fmt.Sprint(claims)
	})

	t.Log("a claim that cannot work is reported")
	for name, claim := range map[string]string{"unknown": "nas9", "twice": "media"} {
		lib := &v1alpha1.MediaLibrary{Spec: *first.Spec.DeepCopy()}
		lib.Name, lib.Namespace, lib.Spec.Claim = name, c.ns, claim
		c.create(lib)
		c.eventually(name, func() (bool, string) {
			c.must(c.Get(c.ctx, client.ObjectKeyFromObject(lib), lib))
			r := meta.FindStatusCondition(lib.Status.Conditions, v1alpha1.ConditionReady)
			return r != nil && r.Reason == "InvalidClaim", fmt.Sprintf("%+v", r)
		})
	}
	if n := len(c.pods()); n != 2 {
		t.Errorf("%d pods", n)
	}
}

// The operator looks for each claim in the folder with its name.
func TestChartMountsMoreClaims(t *testing.T) {
	t.Parallel()
	got, problem := helm(t, "--set=media.moreClaims={nas2,nas3.x}")
	if problem != "" {
		t.Fatal(problem)
	}
	data, err := yaml.Marshal(got["Deployment/ffkube"].Object)
	if err != nil {
		t.Fatal(err)
	}
	var d appsv1.Deployment
	if err := yaml.UnmarshalStrict(data, &d); err != nil {
		t.Fatal(err)
	}
	claims := map[string]string{} // by volume
	for _, v := range d.Spec.Template.Spec.Volumes {
		claims[v.Name] = v.PersistentVolumeClaim.ClaimName
	}
	mounts := map[string]corev1.VolumeMount{} // by claim
	for _, m := range d.Spec.Template.Spec.Containers[0].VolumeMounts {
		mounts[claims[m.Name]] = m
	}
	for claim, path := range map[string]string{"media": "/media", "nas2": "/claims/nas2", "nas3.x": "/claims/nas3.x"} {
		if m := mounts[claim]; m.MountPath != path || !m.ReadOnly {
			t.Errorf("%s: %+v", claim, m)
		}
	}
}
