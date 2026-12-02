//go:build e2e

package e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	tg "github.com/tollgate/tollgate/cli"
	"github.com/tollgate/tollgate/services/compiler"
)

const judgeToken = "e2e-judge-token-e2e-judge-token-0123456789"

// refundRule is a refund limit. The only thing that changes between versions is the limit.
func refundRule(key, project string, limit int, note string) string {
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
    steps: [1, 5, 100]
    minSamplesPerStep: 40
    minDurationPerStep: 0s
    gates:
      - { metric: block_rate_delta, max: 0.25 }
# %s
`, key, project, limit, note)
}

type rolloutJSON struct {
	ID        string `json:"id"`
	PolicyKey string `json:"policyKey"`
	Status    string `json:"status"`
	StepIndex int    `json:"stepIndex"`
	Steps     []any  `json:"steps"`
}

// TestTooStrictRuleIsStoppedAtFivePercent is the Phase 2 promise: a rule change that blocks too much is
// paused on its own before it reaches everyone. After "rollout start", no person does anything.
func TestTooStrictRuleIsStoppedAtFivePercent(t *testing.T) {
	cs := os.Getenv("TG_TEST_DATABASE")
	if cs == "" {
		t.Skip("set TG_TEST_DATABASE (make e2e-lite does)")
	}
	_, thisFile, _, _ := runtime.Caller(0)
	root := filepath.Dir(filepath.Dir(thisFile))
	dir := t.TempDir()
	exe := func(n string) string {
		if runtime.GOOS == "windows" {
			return filepath.Join(dir, n+".exe")
		}
		return filepath.Join(dir, n)
	}
	for name, pkg := range map[string]string{"compiler": "./services/compiler/cmd/compiler", "relay": "./services/relay/cmd/relay", "gateway": "./services/gateway/cmd/gateway",
		"toolbox": "./services/toolbox/cmd/toolbox", "judge": "./services/canary-judge/cmd/canary-judge"} {
		goBuild(t, root, exe(name), pkg)
	}
	apiDll := filepath.Join(root, "services", "policy-api", "src", "bin", "Debug", "net10.0", "Tollgate.PolicyApi.dll")
	if _, err := os.Stat(apiDll); err != nil {
		t.Fatalf("build policy-api first: dotnet build services/policy-api/src (%v)", err)
	}
	compilerAddr, judgeAddr, apiAddr, relayAddr, toolboxAddr, gwAddr := freeAddr(t), freeAddr(t), freeAddr(t), freeAddr(t), freeAddr(t), freeAddr(t)

	start(t, dir, "compiler", []string{"TG_COMPILER_ADDR=" + compilerAddr, "TG_COMPILER_TOKEN=" + compilerToken, "TG_SIGNING_KEY_FILE=" + filepath.Join(dir, "signing.pem")}, exe("compiler"))
	waitFor(t, "the compiler", 20*time.Second, func() bool { return healthy("http://" + compilerAddr + "/healthz") })
	start(t, dir, "judge", []string{"TG_JUDGE_ADDR=" + judgeAddr, "TG_JUDGE_TOKEN=" + judgeToken}, exe("judge"))
	waitFor(t, "the judge", 20*time.Second, func() bool { return healthy("http://" + judgeAddr + "/healthz") })
	start(t, dir, "policy-api", []string{
		"ASPNETCORE_URLS=http://" + apiAddr, "TG_DATABASE_URL=" + cs, "TG_ADMIN_TOKEN=" + adminToken,
		"TG_COMPILER_URL=http://" + compilerAddr, "TG_COMPILER_TOKEN=" + compilerToken,
		"TG_JUDGE_URL=http://" + judgeAddr, "TG_JUDGE_TOKEN=" + judgeToken,
		"TG_CONTROLLER_TICK_MS=200", "TG_CONTROLLER_EVALUATE_MS=300",
	}, "dotnet", apiDll)
	waitFor(t, "policy-api", 60*time.Second, func() bool { return healthy("http://" + apiAddr + "/healthz") })

	var out, errb bytes.Buffer
	env := tg.DefaultEnv()
	env.Stdout, env.Stderr = &out, &errb
	env.Getenv = func(k string) string {
		return map[string]string{"TG_URL": "http://" + apiAddr, "TG_TOKEN": adminToken}[k]
	}
	env.Sleep = func(context.Context, time.Duration) { time.Sleep(10 * time.Millisecond) }
	tgRun := func(args ...string) string {
		t.Helper()
		out.Reset()
		errb.Reset()
		if code := tg.Run(args, env); code != 0 {
			t.Fatalf("tg %v exited %d: %s %s", args, code, out.String(), errb.String())
		}
		return out.String()
	}

	project := fmt.Sprintf("roll%d", time.Now().UnixNano()%1_000_000_000)
	key := "refund-limit-" + project[4:]
	policyDir := filepath.Join(dir, "policies")
	_ = os.MkdirAll(policyDir, 0o700)
	policyFile := filepath.Join(policyDir, "refund.yaml")
	writeRule := func(limit int, note string) {
		_ = os.WriteFile(policyFile, []byte(refundRule(key, project, limit, note)), 0o600)
	}
	writeRule(5000, "version 1")
	tgRun("policy", "apply", policyDir)
	tgRun("publish", "-project", project, "-env", "prod", "-enforce", key)
	keyOut := tgRun("keys", "create", "-project", project, "-env", "prod", "-name", "roll-gateway")
	grab := func(prefix string) string {
		for _, line := range strings.Split(keyOut, "\n") {
			if _, v, ok := strings.Cut(line, prefix); ok {
				return strings.TrimSpace(v)
			}
		}
		t.Fatalf("no %q in %s", prefix, keyOut)
		return ""
	}
	sdkKey, tenantID, envID := grab("TG_SDK_KEY="), grab("tenant id:"), grab("environment id:")

	start(t, dir, "relay", []string{"TG_RELAY_DATABASE_URL=" + pgURL(t, cs, "tg_relay_test", "tg_relay_test_pw"), "TG_RELAY_ADDR=" + relayAddr}, exe("relay"))
	waitFor(t, "the relay", 20*time.Second, func() bool { return healthy("http://" + relayAddr + "/healthz") })
	start(t, dir, "toolbox", []string{"TG_TOOLBOX_ADDR=" + toolboxAddr}, exe("toolbox"))
	waitFor(t, "the toolbox", 20*time.Second, func() bool { return healthy("http://" + toolboxAddr + "/healthz") })

	pubResp, err := http.Get("http://" + compilerAddr + "/v1/public-key")
	if err != nil {
		t.Fatal(err)
	}
	var pk struct{ PublicKeyPem string }
	_ = json.NewDecoder(pubResp.Body).Decode(&pk)
	pubResp.Body.Close()
	pubFile := filepath.Join(dir, "compiler-public.pem")
	_ = os.WriteFile(pubFile, []byte(pk.PublicKeyPem), 0o600)
	cfg, _ := json.Marshal(map[string]any{
		"listen": gwAddr, "relayUrl": "http://" + relayAddr, "tenantId": tenantID, "environmentId": envID,
		"publicKeyFile": pubFile, "cachePath": filepath.Join(dir, "bundle-cache.json"),
		"servers": map[string]any{"toolbox": map[string]any{"url": "http://" + toolboxAddr + "/mcp"}},
	})
	cfgFile := filepath.Join(dir, "gateway.json")
	_ = os.WriteFile(cfgFile, cfg, 0o600)
	start(t, dir, "gateway", []string{"TG_GATEWAY_CONFIG=" + cfgFile, "TG_SDK_KEY=" + sdkKey, "TG_AGENT_SECRET=" + agentSecret}, exe("gateway"))
	waitFor(t, "the gateway", 20*time.Second, func() bool { return healthy("http://" + gwAddr + "/healthz") })
	bundleVersion := func() int {
		res, err := http.Get("http://" + gwAddr + "/healthz")
		if err != nil {
			return -1
		}
		defer res.Body.Close()
		var h struct{ BundleVersion int }
		_ = json.NewDecoder(res.Body).Decode(&h)
		return h.BundleVersion
	}
	waitFor(t, "bundle 1", 20*time.Second, func() bool { return bundleVersion() == 1 })

	// Three groups of agents, chosen by where the rule's cohort puts them:
	// inFirst is in the 1 percent cohort, inSecond joins at 5 percent, outside stays on version 1 until 100 percent.
	const perGroup = 6 // the judge needs calls from several different agents on each side
	var inFirst, inSecond, outside []string
	for i := 0; len(inFirst) < perGroup || len(inSecond) < perGroup || len(outside) < perGroup; i++ {
		id := fmt.Sprintf("agent-%d", i)
		switch b := compiler.Bucket(key, id); {
		case b < 100 && len(inFirst) < perGroup:
			inFirst = append(inFirst, id)
		case b >= 100 && b < 500 && len(inSecond) < perGroup:
			inSecond = append(inSecond, id)
		case b >= 500 && len(outside) < perGroup:
			outside = append(outside, id)
		}
	}
	ag := agent{gw: "http://" + gwAddr, secret: agentSecret}
	support := []string{"support-agents"}
	// refunds sends n calls spread over the agents and returns how many were denied.
	refunds := func(ids []string, n, amount int) (denied int) {
		for i := 0; i < n; i++ {
			id := ids[i%len(ids)]
			if _, reason := ag.tool(t, id, support, "crm.refund", map[string]any{"order_id": fmt.Sprintf("%s-%d", id, i), "amount": amount}); reason == "PERMISSION_DENIED" {
				denied++
			}
		}
		return denied
	}

	get := func() rolloutJSON {
		req, _ := http.NewRequest("GET", "http://"+apiAddr+"/v1/rollouts?env=prod", nil)
		req.Header.Set("Authorization", "Bearer "+adminToken)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		var l struct{ Items []rolloutJSON }
		_ = json.NewDecoder(res.Body).Decode(&l)
		for _, it := range l.Items { // the database may hold rollouts of other projects
			if it.PolicyKey == key {
				return it
			}
		}
		t.Fatalf("no rollout for %s among %d", key, len(l.Items))
		return rolloutJSON{}
	}

	// Version 2 is far too strict: it allows refunds only up to 10. It is rolled out with no one watching.
	writeRule(10, "version 2, too strict")
	tgRun("policy", "apply", policyDir)
	tgRun("rollout", "start", "-rule", key, "-version", "2", "-env", "prod")
	waitFor(t, "bundle 2 (1 percent)", 20*time.Second, func() bool { return bundleVersion() == 2 })

	// 1 percent step: the few agents on version 2 only make small refunds, so nothing goes wrong. The judge moves on by itself.
	if d := refunds(inFirst, 60, 5); d != 0 {
		t.Fatalf("small refunds must pass on version 2: %d denied", d)
	}
	refunds(outside, 60, 100)
	waitFor(t, "the controller to move the rollout to 5 percent", 40*time.Second, func() bool { return get().StepIndex >= 1 })
	if r := get(); r.Status != "canary" {
		t.Fatalf("at 5 percent the rollout must be running, it is %s", r.Status)
	}

	// 5 percent step: agents that just joined make normal refunds, which version 2 blocks.
	waitFor(t, "bundle 3 (5 percent)", 20*time.Second, func() bool { return bundleVersion() == 3 })
	if d := refunds(inSecond, 60, 100); d != 60 {
		t.Fatalf("version 2 must block refunds over 10 for the newly exposed agents: %d of 60 denied", d)
	}
	refunds(outside, 60, 100)

	waitFor(t, "the controller to roll the change back", 40*time.Second, func() bool { return get().Status == "rolled_back" })
	r := get()
	if r.StepIndex != 1 || fmt.Sprint(r.Steps[r.StepIndex]) != "5" {
		t.Fatalf("it must stop at the 5 percent step, it stopped at index %d of %v", r.StepIndex, r.Steps)
	}

	// The record shows the controller did it, and why.
	req, _ := http.NewRequest("GET", "http://"+apiAddr+"/v1/rollouts/"+r.ID+"/events", nil)
	req.Header.Set("Authorization", "Bearer "+adminToken)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var ev struct {
		Items []struct{ Kind, Actor, Message string }
	}
	_ = json.NewDecoder(res.Body).Decode(&ev)
	res.Body.Close()
	var sawFail, sawBack, sawStep bool
	for _, e := range ev.Items {
		switch e.Kind {
		case "gate_failed":
			sawFail = e.Actor == "controller" && strings.Contains(e.Message, "At step 5") && strings.Contains(e.Message, "percentage points")
		case "rolled_back":
			sawBack = e.Actor == "controller"
		case "step_advanced":
			sawStep = sawStep || e.Actor == "controller"
		}
		if e.Actor != "controller" && e.Kind != "started" {
			t.Fatalf("no person acted after the start, but %s was done by %s", e.Kind, e.Actor)
		}
	}
	if !sawFail || !sawBack || !sawStep {
		t.Fatalf("expected the controller to advance, fail the gate and roll back: %+v", ev.Items)
	}

	// The gateway is back on version 1: the same refund the rule blocked now goes through.
	waitFor(t, "the rollback bundle", 20*time.Second, func() bool { return bundleVersion() >= 4 })
	if d := refunds(inSecond[:1], 1, 100); d != 0 {
		t.Fatal("after the rollback, version 1 must be in force again")
	}
	t.Logf("version 2 was stopped at 5%% by the controller alone; the gateway ended on bundle %d", bundleVersion())
}
