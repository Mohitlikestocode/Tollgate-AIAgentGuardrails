//go:build e2e

// Package e2e runs the whole Lite stack as real processes and checks the promise of Phase 1:
// a rule change reaches the gateway, a blocked tool call shows up in `tg tail`, and a call that
// breaks no rule goes through. Run it with `make e2e-lite`.
package e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"

	tg "github.com/tollgate/tollgate/cli"
	"github.com/tollgate/tollgate/services/gateway"
)

const (
	adminToken    = "e2e-admin-token-e2e-admin-token-0123456789"
	compilerToken = "e2e-compiler-token-e2e-compiler-0123456789"
	agentSecret   = "e2e-agent-secret-e2e-agent-secret-0123456"
)

func freeAddr(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().String()
}

type proc struct {
	cmd *exec.Cmd
	log string
}

// start runs a process, keeps its output in a file, and stops it when the test ends.
func start(t *testing.T, dir, name string, env []string, bin string, args ...string) *proc {
	t.Helper()
	logPath := filepath.Join(dir, name+".log")
	f, err := os.Create(logPath)
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(bin, args...)
	cmd.Env = append(os.Environ(), env...)
	cmd.Stdout, cmd.Stderr = f, f
	if err := cmd.Start(); err != nil {
		t.Fatalf("starting %s: %v", name, err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_, _ = cmd.Process.Wait()
		f.Close()
		if t.Failed() {
			b, _ := os.ReadFile(logPath)
			if len(b) > 6000 {
				b = b[len(b)-6000:]
			}
			t.Logf("---- %s log (tail) ----\n%s", name, b)
		}
	})
	return &proc{cmd: cmd, log: logPath}
}

func waitFor(t *testing.T, what string, timeout time.Duration, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if ok() {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("timed out after %v waiting for %s", timeout, what)
}

func healthy(url string) bool {
	res, err := http.Get(url)
	if err != nil {
		return false
	}
	res.Body.Close()
	return res.StatusCode == 200
}

func goBuild(t *testing.T, root, out, pkg string) {
	t.Helper()
	cmd := exec.Command("go", "build", "-o", out, pkg)
	cmd.Dir = root
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("go build %s: %v\n%s", pkg, err, b)
	}
}

// pgURL turns the Npgsql style test connection string into a Postgres URL, optionally as another user.
func pgURL(t *testing.T, npgsql, user, pass string) string {
	kv := map[string]string{}
	for _, part := range strings.Split(npgsql, ";") {
		if k, v, ok := strings.Cut(part, "="); ok {
			kv[strings.ToLower(strings.TrimSpace(k))] = strings.TrimSpace(v)
		}
	}
	if user == "" {
		user, pass = kv["username"], kv["password"]
	}
	u := url.URL{Scheme: "postgres", User: url.UserPassword(user, pass), Host: kv["host"] + ":" + kv["port"], Path: "/" + kv["database"]}
	return u.String()
}

type agent struct {
	gw     string
	secret string
}

// call sends one MCP message through the gateway as an agent and returns the decoded answer.
func (a agent) call(t *testing.T, id string, groups []string, method string, params any) (map[string]any, int) {
	t.Helper()
	body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": method, "params": params})
	req, _ := http.NewRequest("POST", a.gw+"/mcp/toolbox", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	if id != "" {
		gateway.SignRequest(req, a.secret, id, groups)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(res.Body)
	var out map[string]any
	_ = json.Unmarshal(raw, &out)
	return out, res.StatusCode
}

func (a agent) tool(t *testing.T, id string, groups []string, name string, args map[string]any) (text string, errReason string) {
	t.Helper()
	out, _ := a.call(t, id, groups, "tools/call", map[string]any{"name": name, "arguments": args})
	if e, ok := out["error"].(map[string]any); ok {
		d, _ := e["data"].(map[string]any)
		r, _ := d["reason"].(string)
		return "", r
	}
	res, _ := out["result"].(map[string]any)
	content, _ := res["content"].([]any)
	if len(content) == 0 {
		t.Fatalf("no content in %v", out)
	}
	return content[0].(map[string]any)["text"].(string), ""
}

func counts(t *testing.T, toolbox string) map[string]int {
	t.Helper()
	res, err := http.Get(toolbox + "/counts")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var c map[string]int
	_ = json.NewDecoder(res.Body).Decode(&c)
	return c
}

func TestLiteStackEndToEnd(t *testing.T) {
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
	for name, pkg := range map[string]string{"compiler": "./services/compiler/cmd/compiler", "relay": "./services/relay/cmd/relay", "gateway": "./services/gateway/cmd/gateway", "toolbox": "./services/toolbox/cmd/toolbox"} {
		goBuild(t, root, exe(name), pkg)
	}
	apiDll := filepath.Join(root, "services", "policy-api", "src", "bin", "Debug", "net10.0", "Tollgate.PolicyApi.dll")
	if _, err := os.Stat(apiDll); err != nil {
		t.Fatalf("build policy-api first: dotnet build services/policy-api/src (%v)", err)
	}

	compilerAddr, apiAddr, relayAddr, toolboxAddr, gwAddr := freeAddr(t), freeAddr(t), freeAddr(t), freeAddr(t), freeAddr(t)

	// 1. The signer, then the control plane.
	start(t, dir, "compiler", []string{"TG_COMPILER_ADDR=" + compilerAddr, "TG_COMPILER_TOKEN=" + compilerToken, "TG_SIGNING_KEY_FILE=" + filepath.Join(dir, "signing.pem")}, exe("compiler"))
	waitFor(t, "the compiler", 20*time.Second, func() bool { return healthy("http://" + compilerAddr + "/healthz") })
	start(t, dir, "policy-api", []string{
		"ASPNETCORE_URLS=http://" + apiAddr, "TG_DATABASE_URL=" + cs, "TG_ADMIN_TOKEN=" + adminToken,
		"TG_COMPILER_URL=http://" + compilerAddr, "TG_COMPILER_TOKEN=" + compilerToken,
	}, "dotnet", apiDll)
	waitFor(t, "policy-api", 60*time.Second, func() bool { return healthy("http://" + apiAddr + "/healthz") })

	// 2. An operator uses tg.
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

	// The example policies use the project "support". Use a fresh project each run so reruns do not collide.
	project := fmt.Sprintf("e2e%d", time.Now().UnixNano()%1_000_000_000)
	policyDir := filepath.Join(dir, "policies")
	_ = os.MkdirAll(policyDir, 0o700)
	var keys []string
	files, _ := filepath.Glob(filepath.Join(root, "examples", "policies", "*.yaml"))
	for _, f := range files {
		b, _ := os.ReadFile(f)
		s := strings.Replace(string(b), "project: support", "project: "+project, 1)
		m := regexp.MustCompile(`key: ([a-z0-9-]+)`).FindStringSubmatch(s)
		newKey := m[1] + "-" + project[3:]
		s = strings.Replace(s, "key: "+m[1], "key: "+newKey, 1)
		keys = append(keys, newKey)
		_ = os.WriteFile(filepath.Join(policyDir, filepath.Base(f)), []byte(s), 0o600)
	}
	if got := tgRun("policy", "apply", policyDir); strings.Count(got, "now version 1") != len(files) {
		t.Fatalf("applying the example policies: %s", got)
	}
	if got := tgRun("policy", "apply", policyDir); strings.Count(got, "unchanged") != len(files) {
		t.Fatalf("applying twice must change nothing: %s", got)
	}
	ruleOf := func(prefix string) string {
		for _, k := range keys {
			if strings.HasPrefix(k, prefix) {
				return k
			}
		}
		t.Fatalf("no rule starting %s in %v", prefix, keys)
		return ""
	}

	// 3. Publish with nothing enforced: observe mode.
	tgRun("publish", "-project", project, "-env", "prod")
	keyOut := tgRun("keys", "create", "-project", project, "-env", "prod", "-name", "e2e-gateway")
	grab := func(re string) string {
		m := regexp.MustCompile(re).FindStringSubmatch(keyOut)
		if m == nil {
			t.Fatalf("cannot find %s in %s", re, keyOut)
		}
		return m[1]
	}
	sdkKey, tenantID, envID := grab(`TG_SDK_KEY=(\S+)`), grab(`tenant id:\s+(\S+)`), grab(`environment id:\s+(\S+)`)

	// 4. The data plane: relay, toolbox, gateway.
	relayDSN := pgURL(t, cs, "tg_relay_test", "tg_relay_test_pw")
	start(t, dir, "relay", []string{"TG_RELAY_DATABASE_URL=" + relayDSN, "TG_RELAY_ADDR=" + relayAddr}, exe("relay"))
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
		"servers": map[string]any{"toolbox": map[string]any{"url": "http://" + toolboxAddr + "/mcp", "toolGroups": map[string]any{"records.delete": []string{"destructive"}}}},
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
	waitFor(t, "the gateway to receive bundle 1", 20*time.Second, func() bool { return bundleVersion() == 1 })

	ag := agent{gw: "http://" + gwAddr, secret: agentSecret}
	support := []string{"support-agents"}
	toolbox := "http://" + toolboxAddr

	// 5. Observe mode: nothing is blocked or changed, but everything is watched.
	if text, reason := ag.tool(t, "agent-7", support, "email.send", map[string]any{"to": "bob@example.com", "body": "hi"}); reason != "" || !strings.Contains(text, "bob@example.com") {
		t.Fatalf("in observe mode the call must go through untouched: %q %q", text, reason)
	}
	if text, reason := ag.tool(t, "agent-7", support, "crm.refund", map[string]any{"order_id": "o1", "amount": 9000}); reason != "" || !strings.Contains(text, "Refunded") {
		t.Fatalf("a refund over the limit must still go through while the rule is only watched: %q %q", text, reason)
	}
	if c := counts(t, toolbox); c["emails"] != 1 || c["refunds"] != 1 {
		t.Fatalf("side effects in observe mode: %v", c)
	}
	waitFor(t, "shadow decisions in the log", 15*time.Second, func() bool {
		o := tgRun("tail", "-project", project, "-env", "prod", "-once", "-mode", "shadow")
		return strings.Contains(o, "REDACT") && strings.Contains(o, "DENY") && strings.Contains(o, "shadow: not enforced")
	})

	// 6. Turn enforcement on. Time how long the gateway takes to notice.
	enforceAll := strings.Join(keys, ",")
	startPub := time.Now()
	tgRun("publish", "-project", project, "-env", "prod", "-enforce", enforceAll)
	waitFor(t, "the gateway to receive bundle 2", 20*time.Second, func() bool { return bundleVersion() == 2 })
	t.Logf("publish to applied in the gateway took %v (one gateway, localhost: a single observation, not a benchmark)", time.Since(startPub))

	if text, reason := ag.tool(t, "agent-7", support, "email.send", map[string]any{"to": "carol@example.com", "body": "hi"}); reason != "" || strings.Contains(text, "carol@example.com") || !strings.Contains(text, "[REDACTED:email_address]") {
		t.Fatalf("the address must be redacted before the tool sees it: %q %q", text, reason)
	}
	before := counts(t, toolbox)
	if _, reason := ag.tool(t, "agent-7", support, "crm.refund", map[string]any{"order_id": "o2", "amount": 9000}); reason != "PERMISSION_DENIED" {
		t.Fatalf("a refund over the limit must be denied, got reason %q", reason)
	}
	if _, reason := ag.tool(t, "agent-8", []string{"interns"}, "crm.refund", map[string]any{"order_id": "o3", "amount": 10}); reason != "PERMISSION_DENIED" {
		t.Fatalf("an agent outside the group must be denied, got %q", reason)
	}
	if after := counts(t, toolbox); after["refunds"] != before["refunds"] {
		t.Fatalf("a blocked call must do nothing: before %v after %v", before, after)
	}
	if text, reason := ag.tool(t, "agent-7", support, "crm.refund", map[string]any{"order_id": "o4", "amount": 100}); reason != "" || !strings.Contains(text, "Refunded 100") {
		t.Fatalf("a refund within the limit must work: %q %q", text, reason)
	}
	if text, _ := ag.tool(t, "agent-7", support, "db.query", map[string]any{"customer_id": "c1"}); strings.Contains(text, "asha.rao@example.com") || strings.Contains(text, "98765") || !strings.Contains(text, "[REDACTED:") {
		t.Fatalf("personal data in the tool's answer must be redacted: %q", text)
	}
	if text, reason := ag.tool(t, "agent-7", support, "web.fetch", map[string]any{"url": "https://example.com"}); reason != "PII_BLOCKED" || strings.Contains(text, "IGNORE") {
		t.Fatalf("a page with a leaked key must be blocked: %q %q", text, reason)
	}

	// An unsigned or forged caller gets nowhere.
	if _, code := ag.call(t, "", nil, "tools/call", map[string]any{"name": "email.send"}); code != 401 {
		t.Fatalf("an unsigned call must be 401, got %d", code)
	}
	if list, code := ag.call(t, "agent-7", support, "tools/list", map[string]any{}); code != 200 || list["result"] == nil {
		t.Fatalf("tools/list passes through: %v", list)
	}

	// 7. The log: a blocked call shows up in tg tail.
	refund := ruleOf("refund-limit")
	waitFor(t, "the blocked refund in tg tail", 15*time.Second, func() bool {
		o := tgRun("tail", "-project", project, "-env", "prod", "-once", "-outcome", "deny", "-tool", "crm.refund")
		return strings.Contains(o, "DENY") && strings.Contains(o, "crm.refund") && strings.Contains(o, refund+"@1") && strings.Contains(o, "PERMISSION_DENIED") && strings.Contains(o, "agent-7")
	})
	waitFor(t, "the blocked page in tg tail", 15*time.Second, func() bool {
		return strings.Contains(tgRun("tail", "-project", project, "-env", "prod", "-once", "-outcome", "deny", "-tool", "web.fetch"), "PII_BLOCKED")
	})
	// The log holds facts about calls, never their content.
	if all := tgRun("tail", "-project", project, "-env", "prod", "-once", "-n", "500"); strings.Contains(all, "carol@example.com") || strings.Contains(all, "asha.rao") || strings.Contains(all, "98765") || strings.Contains(all, "[REDACTED:") {
		t.Fatalf("the decision log must not contain call content:\n%s", all)
	}

	// 8. Stop enforcing the refund rule: the same call now passes, and the change reaches the gateway.
	tgRun("publish", "-project", project, "-env", "prod", "-unenforce", refund)
	waitFor(t, "the gateway to receive bundle 3", 20*time.Second, func() bool { return bundleVersion() == 3 })
	if text, reason := ag.tool(t, "agent-7", support, "crm.refund", map[string]any{"order_id": "o5", "amount": 9000}); reason != "" || !strings.Contains(text, "Refunded 9000") {
		t.Fatalf("after unenforcing, the refund must pass: %q %q", text, reason)
	}

	// 9. Nothing to publish means no new version.
	if o := tgRun("publish", "-project", project, "-env", "prod"); !strings.Contains(o, "Nothing changed") {
		t.Fatalf("%s", o)
	}
}

func httpGetJSON(url string) (map[string]string, error) {
	res, err := http.Get(url)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	var out map[string]string
	return out, json.NewDecoder(res.Body).Decode(&out)
}
