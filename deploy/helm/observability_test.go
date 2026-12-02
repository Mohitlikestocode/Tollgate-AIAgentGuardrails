package helmcheck

import (
	"encoding/json"
	"os"
	"regexp"
	"testing"

	"gopkg.in/yaml.v3"
)

func TestDashboardAndScrapeConfigAreValidAndUseRealMetrics(t *testing.T) {
	b, err := os.ReadFile("../observability/grafana-dashboard.json")
	if err != nil {
		t.Fatal(err)
	}
	var d struct {
		Title  string
		Panels []struct {
			Title   string
			Targets []struct{ Expr string }
		}
	}
	if err := json.Unmarshal(b, &d); err != nil {
		t.Fatalf("the dashboard is not valid JSON: %v", err)
	}
	if d.Title == "" || len(d.Panels) < 5 {
		t.Fatalf("dashboard looks empty: %+v", d)
	}
	for _, p := range d.Panels {
		if len(p.Targets) == 0 {
			t.Errorf("panel %q has no query", p.Title)
		}
		for _, tg := range p.Targets {
			for _, m := range regexp.MustCompile(`tollgate_[a-z_]+`).FindAllString(tg.Expr, -1) {
				if !knownMetrics[m] {
					t.Errorf("panel %q uses metric %s, which no service exports", p.Title, m)
				}
			}
		}
	}
	pb, err := os.ReadFile("../observability/prometheus.yml")
	if err != nil {
		t.Fatal(err)
	}
	var cfg struct {
		ScrapeConfigs []struct {
			JobName string `yaml:"job_name"`
		} `yaml:"scrape_configs"`
	}
	if err := yaml.Unmarshal(pb, &cfg); err != nil || len(cfg.ScrapeConfigs) != 2 {
		t.Fatalf("scrape config: %v %+v", err, cfg)
	}
}

func TestKindAndArgoFilesParse(t *testing.T) {
	for _, f := range []string{"../kind/kind-config.yaml", "../argocd/tollgate-app.yaml"} {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		var o struct {
			Kind       string `yaml:"kind"`
			APIVersion string `yaml:"apiVersion"`
		}
		if err := yaml.Unmarshal(b, &o); err != nil || o.Kind == "" || o.APIVersion == "" {
			t.Errorf("%s: %v %+v", f, err, o)
		}
	}
}
