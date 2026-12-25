package controller

import (
	"encoding/json"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/prometheus/client_golang/prometheus"
)

const dashboardFile = "../../config/dashboard/ffkube.json"

// A renamed metric or label would only leave a panel empty, which nobody reports.
func TestDashboardUsesExistingMetrics(t *testing.T) {
	labels := map[string][]string{} // by metric
	desc := regexp.MustCompile(`fqName: "([^"]+)".*variableLabels: \{([^}]*)\}`)
	for _, c := range []prometheus.Collector{transcodes, encodedFrames, encodedSeconds, libraryFiles, librarySourceBytes, libraryOutputBytes} {
		ch := make(chan *prometheus.Desc, 1)
		c.Describe(ch)
		m := desc.FindStringSubmatch((<-ch).String())
		if m == nil {
			t.Fatal("the text of a metric description has changed")
		}
		labels[m[1]] = strings.Split(m[2], ",")
	}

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
	selector := regexp.MustCompile(`(ffkube_\w+)(?:\{([^}]*)\})?`)
	matcher := regexp.MustCompile(`(\w+)=~?"`)
	grouping := regexp.MustCompile(`by \(([^)]*)\)`)
	for _, p := range d.Panels {
		if ids[p.ID] || len(p.Targets) == 0 {
			t.Errorf("%s: needs its own id, and a query", p.Title)
		}
		ids[p.ID] = true
		for _, q := range p.Targets {
			var known []string // of any metric in this query
			for _, m := range selector.FindAllStringSubmatch(q.Expr, -1) {
				has, exists := labels[m[1]]
				if !exists {
					t.Errorf("%s: %s does not exist", p.Title, m[1])
				}
				used[m[1]], known = true, append(known, has...)
				for _, l := range matcher.FindAllStringSubmatch(m[2], -1) {
					if !slices.Contains(has, l[1]) {
						t.Errorf("%s: %s has no label %s", p.Title, m[1], l[1])
					}
				}
			}
			for _, g := range grouping.FindAllStringSubmatch(q.Expr, -1) {
				for l := range strings.SplitSeq(g[1], ", ") {
					if !slices.Contains(known, l) {
						t.Errorf("%s: no metric has the label %s", p.Title, l)
					}
				}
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
