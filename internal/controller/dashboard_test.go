package controller

import (
	"encoding/json"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/prometheus/client_golang/prometheus"
	"sigs.k8s.io/yaml"

	"github.com/Toastyice/ffkube/api/v1alpha1"
)

const dashboardFile = "../../config/dashboard/ffkube.json"

// metricLabels returns the labels of the metrics that queries may use.
func metricLabels(t *testing.T) map[string][]string {
	t.Helper()
	labels := map[string][]string{}
	desc := regexp.MustCompile(`fqName: "([^"]+)".*variableLabels: \{([^}]*)\}`)
	for _, c := range []prometheus.Collector{queueSize, encodedFrames, encodedSeconds, libraryFiles, librarySourceBytes, libraryOutputBytes, ffmpegJobs, ffmpegJobsFinished} {
		ch := make(chan *prometheus.Desc, 1)
		c.Describe(ch)
		m := desc.FindStringSubmatch((<-ch).String())
		if m == nil {
			t.Fatal("the text of a metric description has changed")
		}
		labels[m[1]] = strings.Split(m[2], ",")
	}
	return labels
}

var (
	selector = regexp.MustCompile(`(ffkube_\w+)(?:\{([^}]*)\})?`)
	matcher  = regexp.MustCompile(`(\w+)=~?"`)
	grouping = regexp.MustCompile(`by \(([^)]*)\)`)
)

// checkQuery returns the metrics that a query uses.
func checkQuery(t *testing.T, title, query string, labels map[string][]string) []string {
	t.Helper()
	var used, known []string
	for _, m := range selector.FindAllStringSubmatch(query, -1) {
		has, exists := labels[m[1]]
		if !exists {
			t.Errorf("%s: %s does not exist", title, m[1])
		}
		used, known = append(used, m[1]), append(known, has...)
		for _, l := range matcher.FindAllStringSubmatch(m[2], -1) {
			if !slices.Contains(has, l[1]) {
				t.Errorf("%s: %s has no label %s", title, m[1], l[1])
			}
		}
	}
	for _, g := range grouping.FindAllStringSubmatch(query, -1) {
		for l := range strings.SplitSeq(g[1], ", ") {
			if !slices.Contains(known, l) {
				t.Errorf("%s: no metric has the label %s", title, l)
			}
		}
	}
	return used
}

// An alert with a wrong name never fires, which looks like good news.
func TestAlertsUseExistingMetrics(t *testing.T) {
	data, err := os.ReadFile("../../config/alerts/ffkube.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var rule struct {
		Spec struct {
			Groups []struct {
				Rules []struct{ Alert, Expr string }
			}
		}
	}
	if err := yaml.Unmarshal(data, &rule); err != nil {
		t.Fatal(err)
	}
	labels, found := metricLabels(t), 0
	for _, g := range rule.Spec.Groups {
		for _, r := range g.Rules {
			found += len(checkQuery(t, r.Alert, r.Expr, labels))
			if m := regexp.MustCompile(`phase="(\w+)"`).FindStringSubmatch(r.Expr); m == nil || m[1] != string(v1alpha1.PhaseFailed) {
				t.Errorf("%s: wrong phase in %s", r.Alert, r.Expr)
			}
		}
	}
	if found == 0 {
		t.Error("no alert uses a metric")
	}
}

// A renamed metric or label would only leave a panel empty, which nobody reports.
func TestDashboardUsesExistingMetrics(t *testing.T) {
	labels := metricLabels(t)
	data, err := os.ReadFile(dashboardFile)
	if err != nil {
		t.Fatal(err)
	}
	var d struct {
		UID    string
		Panels []struct {
			ID      int
			Title   string
			Targets []struct{ Expr string }
		}
	}
	if err := json.Unmarshal(data, &d); err != nil {
		t.Fatal(err)
	}
	if d.UID != "ffkube" { // links and updates depend on it
		t.Errorf("uid %q", d.UID)
	}
	used, ids := map[string]bool{}, map[int]bool{}
	for _, p := range d.Panels {
		if ids[p.ID] || len(p.Targets) == 0 {
			t.Errorf("%s: needs its own id, and a query", p.Title)
		}
		ids[p.ID] = true
		for _, q := range p.Targets {
			for _, m := range checkQuery(t, p.Title, q.Expr, labels) {
				used[m] = true
			}
		}
	}
	if len(used) != len(labels) {
		t.Errorf("only %v are used", used)
	}
}

func TestChartDashboard(t *testing.T) {
	t.Parallel()
	const name = "ConfigMap/ffkube-dashboard"
	off, problem := helm(t)
	if _, there := off[name]; there || problem != "" {
		t.Errorf("without being asked for: %v %s", there, problem)
	}
	on, problem := helm(t, "--set=dashboard.create=true,dashboard.annotations.grafana_folder=Media")
	if problem != "" {
		t.Fatal(problem)
	}
	o := on[name]
	if o.GetLabels()["grafana_dashboard"] != "1" || o.GetAnnotations()["grafana_folder"] != "Media" {
		t.Errorf("labels %v, annotations %v", o.GetLabels(), o.GetAnnotations())
	}
	want, err := os.ReadFile(dashboardFile)
	if err != nil {
		t.Fatal(err)
	}
	data, _ := o.Object["data"].(map[string]any)
	if got, _ := data["ffkube.json"].(string); strings.TrimSpace(got) != strings.TrimSpace(string(want)) {
		t.Error("the chart has another dashboard than config/dashboard, run make generate")
	}
}
