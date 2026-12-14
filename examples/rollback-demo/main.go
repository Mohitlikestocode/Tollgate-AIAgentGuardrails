// Command rollback-demo shows the whole point of Tollgate in one run, against a stack started with `make up` and `make demo`:
// a refund limit is tightened by mistake, the new version is only watched, the calls it would have broken are listed, and
// the change is rolled back by itself. No agent is ever blocked. It ends by adding the old limit again as the newest version. The agents are scripted, there is no model.
//
// It changes the rule "refund-limit" in support/prod and leaves the old limit (5000) in force. Run it again any time.
//
//	TG_URL           default http://127.0.0.1:8080
//	GATEWAY_URL      default http://127.0.0.1:8083
//	TG_TOKEN         default TG_ADMIN_TOKEN from .env
//	TG_AGENT_SECRET  default the value in .env
package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	tg "github.com/tollgate/tollgate/cli"
	"github.com/tollgate/tollgate/services/gateway"
)

const (
	rule      = "refund-limit"
	project   = "support"
	env       = "prod"
	agents    = 12
	perAgent  = 8
	oldLimit  = 5000
	badLimit  = 50
	waitLimit = 3 * time.Minute
)

// amounts are ordinary refunds. All are under the old limit; most are over the mistaken one.
var amounts = []int{20, 45, 120, 300, 80, 650, 35, 900}

func policy(limit int, note string) string {
	return fmt.Sprintf(`apiVersion: tollgate/v1
kind: Guardrail
metadata:
  key: %s
  project: %s
spec:
  type: tool_permission
  appliesTo: { tools: ["crm.refund"] }
  cedar: |
    permit (
      principal in Tollgate::AgentGroup::"support-agents",
      action == Tollgate::Action::"call_tool",
      resource == Tollgate::Tool::"crm.refund"
    ) when { context.args.amount.lessThanOrEqual(decimal("%d.00")) };
  failureMode: closed
  rollout:
    steps: [shadow, 1, 5, 25, 100]
    minSamplesPerStep: 40
    minDurationPerStep: 0s
    gates:
      - { metric: block_rate_delta, max: 0.05 }
# %s
`, rule, project, limit, note)
}

type demo struct {
	api, gw, token, secret, dir string
	http                        *http.Client
}

type rollout struct {
	ID        string `json:"id"`
	PolicyKey string `json:"policyKey"`
	Status    string `json:"status"`
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "\ndemo stopped:", err)
		os.Exit(1)
	}
}

func run() error {
	started := time.Now()
	dotenv := readDotEnv(".env")
	d := &demo{
		api:    firstOf(os.Getenv("TG_URL"), "http://127.0.0.1:8080"),
		gw:     firstOf(os.Getenv("GATEWAY_URL"), "http://127.0.0.1:8083"),
		token:  firstOf(os.Getenv("TG_TOKEN"), dotenv["TG_ADMIN_TOKEN"]),
		secret: firstOf(os.Getenv("TG_AGENT_SECRET"), dotenv["TG_AGENT_SECRET"]),
		http:   &http.Client{Timeout: 20 * time.Second},
	}
	if d.token == "" || d.secret == "" {
		return errors.New("no secrets found. Run this from the repo root after `make up` and `make demo`")
	}
	if _, err := d.bundleVersion(); err != nil {
		return fmt.Errorf("the gateway at %s does not answer (%w). Run `make up` and `make demo` first", d.gw, err)
	}
	dir, err := os.MkdirTemp("", "tg-demo-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	d.dir = dir

	say("1. The rule today: support agents may refund up to %d.", oldLimit)
	if err := d.stopOldRollouts(); err != nil {
		return err
	}
	if err := d.apply(policy(oldLimit, "demo baseline "+started.Format(time.RFC3339Nano))); err != nil {
		return err
	}
	if err := d.change(func() error {
		_, err := d.tg("publish", "-project", project, "-env", env, "-enforce", rule)
		return err
	}); err != nil {
		return err
	}

	say("2. Someone tightens it to %d by mistake, and rolls it out. It starts watched only.", badLimit)
	if err := d.apply(policy(badLimit, "demo mistake "+started.Format(time.RFC3339Nano))); err != nil {
		return err
	}
	// Leave the old limit as the newest version, however the demo ends: `tg publish -enforce` takes the newest one.
	defer func() {
		if err := d.apply(policy(oldLimit, "demo restored "+started.Format(time.RFC3339Nano))); err != nil {
			fmt.Fprintf(os.Stderr, "could not restore the limit of %d as the newest version of %s: %v\n", oldLimit, rule, err)
		}
	}()
	version, err := d.latestVersion()
	if err != nil {
		return err
	}
	if err := d.change(func() error {
		_, err := d.tg("rollout", "start", "-rule", rule, "-version", fmt.Sprint(version), "-env", env)
		return err
	}); err != nil {
		return err
	}
	r, err := d.find(func(r rollout) bool {
		return r.PolicyKey == rule && r.Status != "rolled_back" && r.Status != "completed"
	})
	if err != nil {
		return err
	}

	say("3. %d agents go on making ordinary refunds (%d calls).", agents, agents*perAgent)
	blocked := 0
	for i := 0; i < agents*perAgent; i++ {
		denied, err := d.refund(fmt.Sprintf("support-bot-%d", i%agents), fmt.Sprintf("A-%d", i), amounts[i%len(amounts)])
		if err != nil {
			return err
		}
		if denied {
			blocked++
		}
	}
	fmt.Printf("   Calls actually blocked: %d\n", blocked)

	say("4. Nobody touches anything. The controller checks the watched decisions.")
	final := r
	for deadline := time.Now().Add(waitLimit); final.Status != "rolled_back"; {
		if time.Now().After(deadline) {
			return fmt.Errorf("the rollout is still %q after %s. Is the canary-judge running?", final.Status, waitLimit)
		}
		time.Sleep(2 * time.Second)
		if final, err = d.find(func(x rollout) bool { return x.ID == r.ID }); err != nil {
			return err
		}
		if final.Status == "completed" {
			return errors.New("the strict rule was rolled out in full, which should not happen")
		}
	}
	fmt.Println("   The controller rolled the change back, and wrote down why:")
	why, err := d.whyFailed(r.ID)
	if err != nil {
		return err
	}
	fmt.Printf("   %q\n", why)

	say("5. What the change would have broken:")
	out, err := d.tg("rollout", "impact", r.ID)
	if err != nil {
		return err
	}
	fmt.Print(out)
	if blocked != 0 {
		return fmt.Errorf("%d calls were blocked, but a watched rule must not block anything", blocked)
	}
	fmt.Printf("\nDone in %d seconds. No agent was blocked, and the limit is still %d.\n", int(time.Since(started).Seconds()), oldLimit)
	fmt.Printf("See it in the console: rollout %s\n", r.ID)
	return nil
}

func say(format string, args ...any) { fmt.Printf("\n"+format+"\n", args...) }

// tg runs the real command line tool in this process.
func (d *demo) tg(args ...string) (string, error) {
	var out, errb bytes.Buffer
	e := tg.DefaultEnv()
	e.Stdout, e.Stderr = &out, &errb
	e.Getenv = func(k string) string { return map[string]string{"TG_URL": d.api, "TG_TOKEN": d.token}[k] }
	if code := tg.Run(args, e); code != 0 {
		return "", fmt.Errorf("tg %s: %s", strings.Join(args, " "), strings.TrimSpace(errb.String()+out.String()))
	}
	return out.String(), nil
}

func (d *demo) apply(yaml string) error {
	file := filepath.Join(d.dir, "refund.yaml")
	if err := os.WriteFile(file, []byte(yaml), 0o600); err != nil {
		return err
	}
	_, err := d.tg("policy", "apply", file)
	return err
}

// change does something that publishes a new bundle and waits until the gateway has it.
func (d *demo) change(do func() error) error {
	before, err := d.bundleVersion()
	if err != nil {
		return err
	}
	if err := do(); err != nil {
		return err
	}
	for deadline := time.Now().Add(30 * time.Second); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
		if now, err := d.bundleVersion(); err == nil && now > before {
			return nil
		}
	}
	return errors.New("the gateway did not get the new rules within 30 seconds. Is the relay running?")
}

func (d *demo) get(url string, admin bool, into any) error {
	req, err := http.NewRequest("GET", url, nil)
	if err != nil {
		return err
	}
	if admin {
		req.Header.Set("Authorization", "Bearer "+d.token)
	}
	res, err := d.http.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return fmt.Errorf("%s answered %d", url, res.StatusCode)
	}
	return json.NewDecoder(res.Body).Decode(into)
}

func (d *demo) bundleVersion() (uint64, error) {
	var h struct {
		BundleVersion uint64 `json:"bundleVersion"`
	}
	err := d.get(d.gw+"/healthz", false, &h)
	return h.BundleVersion, err
}

func (d *demo) rollouts() ([]rollout, error) {
	var l struct {
		Items []rollout `json:"items"`
	}
	err := d.get(d.api+"/v1/rollouts?env="+env, true, &l)
	return l.Items, err
}

func (d *demo) find(match func(rollout) bool) (rollout, error) {
	all, err := d.rollouts()
	if err != nil {
		return rollout{}, err
	}
	for _, r := range all {
		if match(r) {
			return r, nil
		}
	}
	return rollout{}, errors.New("the rollout is not in the list")
}

// whyFailed is what the controller recorded when a check failed.
func (d *demo) whyFailed(id string) (string, error) {
	var l struct {
		Items []struct {
			Kind    string `json:"kind"`
			Message string `json:"message"`
		} `json:"items"`
	}
	if err := d.get(d.api+"/v1/rollouts/"+id+"/events", true, &l); err != nil {
		return "", err
	}
	for _, e := range l.Items {
		if e.Kind == "gate_failed" {
			return e.Message, nil
		}
	}
	return "", errors.New("the rollout was rolled back, but no failed check is recorded: was it rolled back by hand?")
}

// stopOldRollouts rolls back a rollout of the demo rule left over from an interrupted run.
func (d *demo) stopOldRollouts() error {
	all, err := d.rollouts()
	if err != nil {
		return err
	}
	for _, r := range all {
		if r.PolicyKey == rule && r.Status != "rolled_back" && r.Status != "completed" {
			if _, err := d.tg("rollout", "rollback", r.ID); err != nil {
				return err
			}
		}
	}
	return nil
}

func (d *demo) latestVersion() (int, error) {
	var l struct {
		Items []struct {
			Key           string `json:"key"`
			Project       string `json:"project"`
			LatestVersion int    `json:"latestVersion"`
		} `json:"items"`
	}
	if err := d.get(d.api+"/v1/policies", true, &l); err != nil {
		return 0, err
	}
	for _, p := range l.Items {
		if p.Key == rule && p.Project == project {
			return p.LatestVersion, nil
		}
	}
	return 0, fmt.Errorf("the rule %s is not in the list of rules", rule)
}

// refund makes one refund through the gateway and says whether it was blocked.
func (d *demo) refund(agent, order string, amount int) (bool, error) {
	body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call",
		"params": map[string]any{"name": "crm.refund", "arguments": map[string]any{"order_id": order, "amount": amount}}})
	req, err := http.NewRequest("POST", d.gw+"/mcp/toolbox", bytes.NewReader(body))
	if err != nil {
		return false, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	gateway.SignRequest(req, d.secret, agent, []string{"support-agents"})
	res, err := d.http.Do(req)
	if err != nil {
		return false, err
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	var out struct {
		Error *struct {
			Message string `json:"message"`
			Data    struct {
				Reason string `json:"reason"`
			} `json:"data"`
		} `json:"error"`
	}
	if res.StatusCode != 200 || json.Unmarshal(raw, &out) != nil {
		return false, fmt.Errorf("the gateway answered %d: %s", res.StatusCode, strings.TrimSpace(string(raw)))
	}
	if out.Error == nil {
		return false, nil
	}
	if out.Error.Data.Reason != "PERMISSION_DENIED" {
		return false, fmt.Errorf("the gateway refused for another reason: %s", out.Error.Message)
	}
	return true, nil
}

func readDotEnv(path string) map[string]string {
	m := map[string]string{}
	b, err := os.ReadFile(path)
	if err != nil {
		return m
	}
	for _, l := range strings.Split(string(b), "\n") {
		if k, v, ok := strings.Cut(strings.TrimSpace(l), "="); ok && !strings.HasPrefix(k, "#") {
			m[k] = v
		}
	}
	return m
}

func firstOf(a, b string) string {
	if a != "" {
		return a
	}
	return b
}
