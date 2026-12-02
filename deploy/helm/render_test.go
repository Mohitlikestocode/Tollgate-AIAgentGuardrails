// Package helmcheck renders the Helm chart without Helm and checks what comes out. Helm is not needed on a developer
// machine to run it. It does not replace `helm lint` and `helm template` in CI, which check against the real Helm engine.
package helmcheck

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
	"text/template"

	"gopkg.in/yaml.v3"
)

const chartDir = "tollgate"

type files struct{}

func (files) Get(name string) string {
	b, err := os.ReadFile(filepath.Join(chartDir, name))
	if err != nil {
		panic(err)
	}
	return string(b)
}

func merge(dst, src map[string]any) {
	for k, v := range src {
		if sm, ok := v.(map[string]any); ok {
			if dm, ok := dst[k].(map[string]any); ok {
				merge(dm, sm)
				continue
			}
		}
		dst[k] = v
	}
}

func indent(n int, s string) string {
	pad := strings.Repeat(" ", n)
	return pad + strings.ReplaceAll(s, "\n", "\n"+pad)
}

// render runs the templates with the chart's values plus overrides. It supports the small part of Helm's template language
// the chart uses: include, toYaml, nindent, quote, default, lower, int, required and list.
func render(t *testing.T, overrides string) (string, error) {
	t.Helper()
	vb, err := os.ReadFile(filepath.Join(chartDir, "values.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	values := map[string]any{}
	if err := yaml.Unmarshal(vb, &values); err != nil {
		t.Fatal(err)
	}
	if overrides != "" {
		o := map[string]any{}
		if err := yaml.Unmarshal([]byte(overrides), &o); err != nil {
			t.Fatal(err)
		}
		merge(values, o)
	}
	root := map[string]any{
		"Values":  values,
		"Release": map[string]any{"Name": "tollgate", "Service": "Helm"},
		"Files":   files{},
	}
	tpl := template.New("chart")
	funcs := template.FuncMap{
		"include": func(name string, data any) (string, error) {
			var b bytes.Buffer
			err := tpl.ExecuteTemplate(&b, name, data)
			return b.String(), err
		},
		"toYaml": func(v any) string {
			b, err := yaml.Marshal(v)
			if err != nil {
				panic(err)
			}
			return strings.TrimSuffix(string(b), "\n")
		},
		"nindent": func(n int, s string) string { return "\n" + indent(n, s) },
		"indent":  indent,
		"quote":   func(v any) string { return fmt.Sprintf("%q", fmt.Sprint(v)) },
		"default": func(d, v any) any {
			if v == nil || v == "" || v == 0 || v == false {
				return d
			}
			return v
		},
		"lower": strings.ToLower,
		"int": func(v any) int {
			switch n := v.(type) {
			case int:
				return n
			case int64:
				return int(n)
			case float64:
				return int(n)
			}
			return 0
		},
		"required": func(msg string, v any) (any, error) {
			if v == nil || v == "" {
				return nil, fmt.Errorf("%s", msg)
			}
			return v, nil
		},
		"list": func(v ...any) []any { return v },
	}
	tpl.Funcs(funcs)
	paths, _ := filepath.Glob(filepath.Join(chartDir, "templates", "*"))
	sort.Strings(paths)
	for _, p := range paths {
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := tpl.New(filepath.Base(p)).Parse(string(b)); err != nil {
			t.Fatalf("%s: %v", p, err)
		}
	}
	var out strings.Builder
	for _, p := range paths {
		name := filepath.Base(p)
		if strings.HasPrefix(name, "_") {
			continue
		}
		var b bytes.Buffer
		if err := tpl.ExecuteTemplate(&b, name, root); err != nil {
			return "", fmt.Errorf("%s: %w", name, err)
		}
		out.WriteString("\n---\n")
		out.Write(b.Bytes())
	}
	return out.String(), nil
}

type object struct {
	APIVersion string         `yaml:"apiVersion"`
	Kind       string         `yaml:"kind"`
	Metadata   map[string]any `yaml:"metadata"`
	Spec       map[string]any `yaml:"spec"`
	Data       map[string]any `yaml:"data"`
	StringData map[string]any `yaml:"stringData"`
	Raw        string         `yaml:"-"`
}

func (o object) name() string { s, _ := o.Metadata["name"].(string); return s }

var secrets = "secrets:\n  postgresAppPassword: aaaa\n  postgresRelayPassword: bbbb\n  adminToken: cccc\n  compilerToken: dddd\n  judgeToken: eeee\n  clickhousePassword: ffff\n"

func parse(t *testing.T, text string) []object {
	t.Helper()
	var out []object
	for _, doc := range regexp.MustCompile(`(?m)^---\s*$`).Split(text, -1) {
		if strings.TrimSpace(doc) == "" {
			continue
		}
		var o object
		if err := yaml.Unmarshal([]byte(doc), &o); err != nil {
			t.Fatalf("not valid YAML: %v\n%s", err, doc)
		}
		if o.Kind == "" {
			continue // a document that is only comments
		}
		o.Raw = doc
		out = append(out, o)
	}
	return out
}

func find(objs []object, kind, name string) *object {
	for i := range objs {
		if objs[i].Kind == kind && objs[i].name() == name {
			return &objs[i]
		}
	}
	return nil
}

func TestTheDefaultChartRendersEveryService(t *testing.T) {
	text, err := render(t, secrets)
	if err != nil {
		t.Fatal(err)
	}
	objs := parse(t, text)
	for _, c := range []string{"compiler", "judge", "policyapi", "relay", "sink"} {
		n := "tollgate-" + c
		if find(objs, "Deployment", n) == nil || find(objs, "Service", n) == nil {
			t.Errorf("missing Deployment or Service for %s", n)
		}
	}
	for _, d := range []string{"tollgate-postgres", "tollgate-redpanda", "tollgate-clickhouse"} {
		if find(objs, "StatefulSet", d) == nil || find(objs, "Service", d) == nil {
			t.Errorf("missing dev dependency %s", d)
		}
	}
	if find(objs, "Deployment", "tollgate-valkey") == nil || find(objs, "Secret", "tollgate-secrets") == nil || find(objs, "PersistentVolumeClaim", "tollgate-compiler-data") == nil {
		t.Error("missing valkey, secret or the compiler volume")
	}
	if find(objs, "ScaledObject", "tollgate-relay") != nil || find(objs, "PrometheusRule", "tollgate") != nil {
		t.Error("KEDA and monitoring objects must be off by default")
	}
	for _, o := range objs {
		if o.APIVersion == "" || o.name() == "" {
			t.Errorf("an object has no apiVersion or name:\n%s", o.Raw)
		}
	}
}

func TestEveryWorkloadIsLockedDown(t *testing.T) {
	text, _ := render(t, secrets)
	for _, o := range parse(t, text) {
		if o.Kind != "Deployment" || !strings.HasPrefix(o.name(), "tollgate-") || o.name() == "tollgate-valkey" {
			continue
		}
		pod := o.Spec["template"].(map[string]any)["spec"].(map[string]any)
		if pod["securityContext"].(map[string]any)["runAsNonRoot"] != true {
			t.Errorf("%s must run as non root", o.name())
		}
		c := pod["containers"].([]any)[0].(map[string]any)
		sc := c["securityContext"].(map[string]any)
		if sc["readOnlyRootFilesystem"] != true || sc["allowPrivilegeEscalation"] != false {
			t.Errorf("%s needs a read only root file system and no privilege escalation", o.name())
		}
		if c["resources"] == nil || c["readinessProbe"] == nil || c["livenessProbe"] == nil {
			t.Errorf("%s needs resources and probes", o.name())
		}
		if !strings.Contains(fmt.Sprint(c["image"]), ":dev") || strings.Contains(fmt.Sprint(c["image"]), "latest") {
			t.Errorf("%s image %v must use a pinned tag", o.name(), c["image"])
		}
	}
}

func TestServicesSelectTheirWorkloadsAndPortsMatch(t *testing.T) {
	text, _ := render(t, secrets)
	objs := parse(t, text)
	for _, o := range objs {
		if o.Kind != "Service" || !strings.HasPrefix(o.name(), "tollgate-") {
			continue
		}
		sel := o.Spec["selector"].(map[string]any)["app.kubernetes.io/name"]
		var target *object
		for i := range objs {
			if (objs[i].Kind == "Deployment" || objs[i].Kind == "StatefulSet") && objs[i].name() == sel {
				target = &objs[i]
			}
		}
		if target == nil {
			t.Errorf("service %s selects %v, which no workload has", o.name(), sel)
			continue
		}
		labels := target.Spec["template"].(map[string]any)["metadata"].(map[string]any)["labels"].(map[string]any)
		if labels["app.kubernetes.io/name"] != sel {
			t.Errorf("service %s does not match the pod labels of %s", o.name(), target.name())
		}
	}
}

func TestEverySecretKeyThatIsReadExists(t *testing.T) {
	text, _ := render(t, secrets)
	objs := parse(t, text)
	sec := find(objs, "Secret", "tollgate-secrets")
	if sec == nil {
		t.Fatal("no secret")
	}
	for _, m := range regexp.MustCompile(`secretKeyRef: \{ name: tollgate-secrets, key: ([a-z-]+) \}`).FindAllStringSubmatch(text, -1) {
		if _, ok := sec.StringData[m[1]]; !ok {
			t.Errorf("a workload reads secret key %q, which the secret does not have", m[1])
		}
	}
}

func TestDatabaseURLsPointAtTheRightRolesAndPasswords(t *testing.T) {
	text, _ := render(t, secrets)
	for _, want := range []string{
		`TG_DATABASE_URL`, `Username=tollgate_app;Password=$(PG_PASSWORD)`,
		`TG_RELAY_DATABASE_URL`, `postgres://tollgate_relay:$(PG_PASSWORD)@tollgate-postgres:5432/tollgate`,
		`TG_SINK_DATABASE_URL`, `TG_RELAY_KAFKA_BROKERS`, `TG_SINK_CLICKHOUSE_URL`, `TG_RELAY_VALKEY_ADDR`,
	} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q", want)
		}
	}
	// The app role must never be used by the relay, and the relay role never by policy-api (ADR 0011).
	for _, o := range parse(t, text) {
		if o.Kind != "Deployment" {
			continue
		}
		if o.name() == "tollgate-relay" && strings.Contains(o.Raw, "postgres-app-password") {
			t.Error("the relay must not use the app database password")
		}
		if o.name() == "tollgate-policyapi" && strings.Contains(o.Raw, "postgres-relay-password") {
			t.Error("policy-api must not use the relay database password")
		}
	}
}

func TestRelaysAreNotPinnedWhenKedaScalesThem(t *testing.T) {
	text, err := render(t, secrets+"keda:\n  enabled: true\nmonitoring:\n  serviceMonitor: true\n  alerts: true\n")
	if err != nil {
		t.Fatal(err)
	}
	objs := parse(t, text)
	relay := find(objs, "Deployment", "tollgate-relay")
	if _, set := relay.Spec["replicas"]; set {
		t.Error("with KEDA on, the Deployment must not fix its replica count")
	}
	for _, n := range []string{"tollgate-relay", "tollgate-sink"} {
		so := find(objs, "ScaledObject", n)
		if so == nil || so.Spec["scaleTargetRef"].(map[string]any)["name"] != n {
			t.Errorf("no ScaledObject for %s", n)
		}
	}
	if find(objs, "ServiceMonitor", "tollgate") == nil || find(objs, "PrometheusRule", "tollgate") == nil {
		t.Error("monitoring objects are missing")
	}
	// Alert expressions must use metrics that the services really export.
	for _, m := range regexp.MustCompile(`tollgate_[a-z_]+`).FindAllString(text, -1) {
		if strings.HasPrefix(m, "tollgate_relay_") || strings.HasPrefix(m, "tollgate_sink_") {
			if !knownMetrics[m] {
				t.Errorf("the chart uses metric %s, which no service exports", m)
			}
		}
	}
}

var knownMetrics = map[string]bool{
	"tollgate_relay_connections": true, "tollgate_relay_environments": true, "tollgate_relay_auth_failures_total": true,
	"tollgate_relay_decisions_accepted_total": true, "tollgate_relay_decisions_rejected_total": true, "tollgate_relay_decision_batches_failed_total": true,
	"tollgate_sink_written_total": true, "tollgate_sink_skipped_total": true, "tollgate_sink_write_failures_total": true,
}

func TestAnExistingSecretReplacesTheChartsSecretAndMissingSecretsFailTheInstall(t *testing.T) {
	text, err := render(t, "existingSecret: my-secret\n")
	if err != nil {
		t.Fatal(err)
	}
	objs := parse(t, text)
	if find(objs, "Secret", "tollgate-secrets") != nil || !strings.Contains(text, "name: my-secret") {
		t.Error("the chart must use the existing secret and not make its own")
	}
	if _, err := render(t, ""); err == nil || !strings.Contains(err.Error(), "adminToken") && !strings.Contains(err.Error(), "postgresAppPassword") {
		t.Fatalf("an install with no secrets must fail with a clear message, got %v", err)
	}
}

func TestDevDependenciesCanBeTurnedOff(t *testing.T) {
	text, err := render(t, secrets+"dev:\n  dependencies:\n    enabled: false\n")
	if err != nil {
		t.Fatal(err)
	}
	for _, o := range parse(t, text) {
		if o.Kind == "StatefulSet" {
			t.Errorf("no data stores must be created when dev dependencies are off, found %s", o.name())
		}
	}
}
