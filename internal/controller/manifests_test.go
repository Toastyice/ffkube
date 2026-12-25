package controller

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/yaml"
)

// The files a user copies must be accepted as they are, without typos.
func TestShippedManifestsAreAccepted(t *testing.T) {
	if os.Getenv("KUBEBUILDER_ASSETS") == "" {
		t.Skip("KUBEBUILDER_ASSETS is not set, use make test")
	}
	p := plane()
	if p.err != nil {
		t.Fatal(p.err)
	}
	admin, err := client.New(p.cfg, client.Options{Scheme: p.scheme, FieldValidation: metav1.FieldValidationStrict})
	if err != nil {
		t.Fatal(err)
	}
	const ns = "ffkube" // the samples name it
	if err := admin.Create(t.Context(), &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: ns}}); err != nil {
		t.Fatal(err)
	}
	block := regexp.MustCompile("(?s)```yaml\n(apiVersion: ffkube.*?)```")
	examples := 0
	for _, pattern := range []string{"../../profiles/*.yaml", "../../config/samples/*.yaml", "../../README.md", "../../docs/*.md"} {
		files, err := filepath.Glob(pattern)
		if err != nil || len(files) == 0 {
			t.Fatalf("no files match %s: %v", pattern, err)
		}
		for _, f := range files {
			if filepath.Base(f) == "kustomization.yaml" {
				continue // not a cluster object
			}
			data, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			text := string(data)
			if filepath.Ext(f) == ".md" {
				var found []string
				for _, m := range block.FindAllStringSubmatch(text, -1) {
					found = append(found, m[1])
				}
				if examples += len(found); len(found) == 0 {
					continue
				}
				text = strings.Join(found, "\n---\n")
			}
			for doc := range strings.SplitSeq(text, "\n---\n") {
				var o unstructured.Unstructured
				if err := yaml.Unmarshal([]byte(doc), &o.Object); err != nil {
					t.Fatalf("%s: %v", f, err)
				}
				if o.GetNamespace() == "" && o.GetKind() != "PersistentVolume" {
					o.SetNamespace(ns)
				}
				if err := admin.Create(t.Context(), &o, client.DryRunAll); err != nil {
					t.Errorf("%s: %v", f, err)
				}
			}
		}
	}
	if examples == 0 {
		t.Error("the quick start in the README was not found")
	}
}
