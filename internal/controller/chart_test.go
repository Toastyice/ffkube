package controller

import (
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/yaml"
)

const chart = "../../charts/ffkube"

// helm renders the chart. It returns the error output if that fails.
func helm(t *testing.T, args ...string) (map[string]unstructured.Unstructured, string) {
	t.Helper()
	program := os.Getenv("HELM")
	if program == "" {
		t.Skip("HELM is not set, use make test")
	}
	cmd := exec.Command(program, append([]string{"template", "ffkube", chart, "--namespace=ffkube"}, args...)...)
	var problem strings.Builder
	cmd.Stderr = &problem
	out, err := cmd.Output()
	if err != nil {
		return nil, problem.String()
	}
	return objects(t, string(out)), ""
}

func objects(t *testing.T, text string) map[string]unstructured.Unstructured {
	t.Helper()
	all := map[string]unstructured.Unstructured{}
	for doc := range strings.SplitSeq("\n"+text, "\n---\n") {
		var o unstructured.Unstructured
		if err := yaml.Unmarshal([]byte(doc), &o.Object); err != nil {
			t.Fatal(err)
		}
		if len(o.Object) > 0 {
			name := o.GetKind() + "/" + o.GetName()
			if _, twice := all[name]; twice {
				t.Errorf("%s appears twice", name)
			}
			all[name] = o
		}
	}
	return all
}

func operatorArgs(t *testing.T, o unstructured.Unstructured) []string {
	t.Helper()
	data, err := yaml.Marshal(o.Object)
	if err != nil {
		t.Fatal(err)
	}
	var d appsv1.Deployment
	if err := yaml.UnmarshalStrict(data, &d); err != nil {
		t.Fatal(err)
	}
	return d.Spec.Template.Spec.Containers[0].Args
}

func buildOperator(t *testing.T) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "ffkube-operator")
	if out, err := exec.Command("go", "build", "-o", bin, "../../cmd/ffkube-operator").CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	return bin
}

// The cluster tests use config/default. If the chart installs the same, they
// are also true for the chart.
func TestChartInstallsTheSame(t *testing.T) {
	t.Parallel()
	got, problem := helm(t, "--set=image.repository=ffkube/operator,image.tag=dev,crds.keep=false")
	if problem != "" {
		t.Fatal(problem)
	}
	want := map[string]unstructured.Unstructured{}
	files, err := filepath.Glob("../../config/crd/ffkube.io_*.yaml")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range append(files, "../../config/default/deployment.yaml", "../../config/default/rbac.yaml", "../../config/default/namespace.yaml") {
		data, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for name, o := range objects(t, string(data)) {
			want[name] = o
		}
	}
	delete(want, "Namespace/ffkube") // Helm creates it on request

	// Options that only the chart sets must have the program's own default.
	const deployment = "Deployment/ffkube"
	help, _ := exec.Command(buildOperator(t), "-h").CombinedOutput()
	defaults := map[string]string{}
	for _, m := range regexp.MustCompile(`(?m)^  -([a-z-]+).*\n.*\(default "?([^")]+)"?\)$`).FindAllStringSubmatch(string(help), -1) {
		defaults[m[1]] = m[2]
	}
	plain := operatorArgs(t, want[deployment])
	for _, a := range operatorArgs(t, got[deployment]) {
		if slices.Contains(plain, a) {
			continue
		}
		name, value, _ := strings.Cut(strings.TrimPrefix(a, "--"), "=")
		sameTime := false // the program shows 48h as 48h0m0s
		if d, err := time.ParseDuration(value); err == nil {
			sameTime = defaults[name] == d.String()
		}
		if defaults[name] != value && !sameTime {
			t.Errorf("%s, but the program's default is %q", a, defaults[name])
		}
	}

	for name, w := range want {
		g, ok := got[name]
		if !ok {
			t.Errorf("the chart has no %s", name)
			continue
		}
		for _, o := range []unstructured.Unstructured{g, w} {
			for _, path := range [][]string{{"metadata", "labels"}, {"metadata", "namespace"}, {"spec", "selector", "matchLabels"}, {"spec", "template", "metadata", "labels"}} {
				unstructured.RemoveNestedField(o.Object, path...)
			}
			if name == deployment {
				containers, _, _ := unstructured.NestedSlice(o.Object, "spec", "template", "spec", "containers")
				delete(containers[0].(map[string]any), "args") // compared above
				if err := unstructured.SetNestedSlice(o.Object, containers, "spec", "template", "spec", "containers"); err != nil {
					t.Fatal(err)
				}
			}
		}
		if !reflect.DeepEqual(g.Object, w.Object) {
			a, _ := yaml.Marshal(g.Object)
			b, _ := yaml.Marshal(w.Object)
			t.Errorf("%s differs. Chart:\n%.3000s\nconfig:\n%.3000s", name, a, b)
		}
	}
	for name := range got {
		if _, ok := want[name]; !ok {
			t.Errorf("only the chart has %s", name)
		}
	}
}

// The options are plain text to Helm, so the real program must read them.
func TestChartValues(t *testing.T) {
	t.Parallel()
	got, problem := helm(t, "--set=image.tag=v9,converterImage=x/y:1,media.claim=films,media.moreClaims={nas2,nas3.x},conversion.nodes={a,b},conversion.perNode=3,conversion.cpu=2,conversion.memory=1Gi,"+
		"conversion.memoryLimit=2Gi,conversion.runAsUser=4000000,conversion.runAsGroup=7,conversion.retries=0,conversion.jobDeadline=90m,conversion.keepSucceeded=1h30m,conversion.allowArgs=true,"+
		"priorityClass.create=false,priorityClass.name=low,imagePullSecrets[0].name=login,podAnnotations.a=b,nodeSelector.c=d,tolerations[0].key=e")
	if problem != "" {
		t.Fatal(problem)
	}
	args := operatorArgs(t, got["Deployment/ffkube"])
	want := []string{"--media-claim=films", "--more-claims=nas2,nas3.x", "--priority-class=low", "--converter-image=x/y:1", "--run-as-user=4000000", "--run-as-group=7", "--nodes=a,b", "--per-node=3",
		"--cpu=2", "--memory=1Gi", "--memory-limit=2Gi", "--retries=0", "--job-deadline=90m", "--keep-succeeded=1h30m", "--allow-args"}
	if !slices.Equal(args, want) {
		t.Errorf("got  %q\nwant %q", args, want)
	}
	// It checks the namespace after all options, and before it needs a cluster.
	out, _ := exec.Command(buildOperator(t), append(args, "--namespace=")...).CombinedOutput()
	if !strings.Contains(string(out), "--namespace is required") {
		t.Errorf("the operator does not accept the options: %s", out)
	}
	policy := got["NetworkPolicy/ffkube-args"]
	pods, _, _ := unstructured.NestedStringMap(policy.Object, "spec", "podSelector", "matchLabels")
	kinds, _, _ := unstructured.NestedStringSlice(policy.Object, "spec", "policyTypes")
	if _, rules, _ := unstructured.NestedSlice(policy.Object, "spec", "egress"); rules || pods[labelArgs] != "true" || len(pods) != 1 || !slices.Equal(kinds, []string{"Egress"}) {
		t.Errorf("the NetworkPolicy does not block the pods with args: %v", policy.Object)
	}
	for name := range got {
		if strings.HasPrefix(name, "PriorityClass/") {
			t.Error("created a PriorityClass although an existing one is used")
		}
	}
	crds := 0
	for _, o := range got {
		if o.GetKind() == "CustomResourceDefinition" {
			crds++
			if o.GetAnnotations()["helm.sh/resource-policy"] != "keep" {
				t.Errorf("uninstalling would delete %s and everything in it", o.GetName())
			}
		}
	}
	if crds != 4 {
		t.Errorf("%d CRDs, want 4", crds)
	}

	for _, typo := range []string{"conversion.node={a}", "conversion.jobDeadline=2d", "media.claim=", "media.moreClaims={a,a}", "conversion.runAsUser=0", "conversion.allowArgs=2", "conversion.perNode=0"} {
		if _, problem := helm(t, "--set="+typo); problem == "" {
			t.Errorf("%s was accepted", typo)
		}
	}
}
