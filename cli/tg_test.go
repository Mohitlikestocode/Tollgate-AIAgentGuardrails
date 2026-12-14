package tg

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

const token = "cli-test-token-cli-test-token-0123456789"

// fakeAPI answers like policy-api for the calls the CLI makes.
type fakeAPI struct {
	mu        sync.Mutex
	srv       *httptest.Server
	requests  []string
	bodies    []string
	idemKeys  []string
	decisions []map[string]any // newest last
}

func newAPI(t *testing.T) *fakeAPI {
	t.Helper()
	f := &fakeAPI{}
	f.srv = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeAPI) serve(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	f.mu.Lock()
	f.requests = append(f.requests, r.Method+" "+r.URL.RequestURI())
	f.bodies = append(f.bodies, string(body))
	f.idemKeys = append(f.idemKeys, r.Header.Get("Idempotency-Key"))
	f.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	if r.Header.Get("Authorization") != "Bearer "+token {
		w.WriteHeader(401)
		io.WriteString(w, `{"code":"UNAUTHENTICATED","message":"Send your admin token."}`)
		return
	}
	switch {
	case r.URL.Path == "/v1/rollouts/r-1/impact":
		io.WriteString(w, `{"compared":10,"changed":3,"newlyBlocked":3,"newlyAllowed":0,"otherChanges":0,"groups":[{"agent":"billing-agent\u001b[31m","tool":"email.send","phase":"response","oldDecision":"allow","newDecision":"deny","calls":3}]}`)
	case r.URL.Path == "/v1/rollouts/r-empty/impact":
		io.WriteString(w, `{"compared":0,"groups":[]}`)
	case r.URL.Path == "/v1/policies" && r.Method == "GET":
		io.WriteString(w, `{"items":[{"key":"pii","project":"support","type":"content_rule","latestVersion":3}]}`)
	case r.URL.Path == "/v1/policies" && r.Method == "POST":
		if strings.Contains(string(body), "BROKEN") {
			w.WriteHeader(422)
			io.WriteString(w, `{"code":"INVALID_POLICY","message":"The policy has problems. Fix them and try again.","details":{"issues":[{"line":4,"severity":"error","message":"action must be redact"}]}}`)
			return
		}
		w.WriteHeader(201)
		io.WriteString(w, `{"key":"pii","version":2,"created":true}`)
	case strings.HasSuffix(r.URL.Path, "/publish"):
		if strings.Contains(string(body), "nope") {
			w.WriteHeader(400)
			io.WriteString(w, `{"code":"INVALID_REQUEST","message":"There is no rule called 'nope' in project 'support'."}`)
			return
		}
		w.WriteHeader(201)
		io.WriteString(w, `{"version":4,"rules":2,"enforced":1,"shadow":1,"unchanged":false}`)
	case strings.HasSuffix(r.URL.Path, "/keys") && r.Method == "POST":
		w.WriteHeader(201)
		io.WriteString(w, `{"id":"k-1","prefix":"tg_live_abcd","secret":"tg_live_SECRETSECRETSECRET","tenantId":"t-1","environmentId":"e-1"}`)
	case strings.HasSuffix(r.URL.Path, "/keys"):
		io.WriteString(w, `{"items":[{"id":"k-1","name":"gw","prefix":"tg_live_abcd","revokedAt":null},{"id":"k-2","name":"old","prefix":"tg_live_wxyz","revokedAt":"2026-12-01T00:00:00Z"}]}`)
	case strings.HasSuffix(r.URL.Path, "/revoke"):
		w.WriteHeader(204)
	case r.URL.Path == "/v1/rollouts" && r.Method == "POST":
		w.WriteHeader(201)
		io.WriteString(w, rolloutJSON)
	case r.URL.Path == "/v1/rollouts":
		io.WriteString(w, `{"items":[`+rolloutJSON+`]}`)
	case strings.HasPrefix(r.URL.Path, "/v1/rollouts/"):
		if strings.Contains(r.URL.Path, "missing") {
			w.WriteHeader(404)
			io.WriteString(w, `{"code":"NOT_FOUND","message":"There is no such rollout."}`)
			return
		}
		io.WriteString(w, rolloutJSON)
	case r.URL.Path == "/v1/decisions":
		f.mu.Lock()
		defer f.mu.Unlock()
		after := r.URL.Query().Get("after_id")
		var items []map[string]any
		if after != "" {
			for _, d := range f.decisions {
				if int64(d["id"].(int)) > atoi(after) {
					items = append(items, d)
				}
			}
		} else {
			for i := len(f.decisions) - 1; i >= 0; i-- {
				items = append(items, f.decisions[i])
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"items": items})
	default:
		w.WriteHeader(404)
		io.WriteString(w, `{"code":"NOT_FOUND","message":"no such route"}`)
	}
}

func atoi(s string) int64 {
	var n int64
	for _, c := range s {
		n = n*10 + int64(c-'0')
	}
	return n
}

func (f *fakeAPI) last() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.requests[len(f.requests)-1]
}

func decision(id int, outcome, mode string) map[string]any {
	return map[string]any{"id": id, "time": time.Date(2026, 12, 2, 10, 0, id, 0, time.UTC).Format(time.RFC3339), "agentId": "agent-1", "tool": "email.send",
		"phase": "request", "rule": "pii", "version": 2, "mode": mode, "outcome": outcome, "reason": "PII_BLOCKED", "latencyUs": 12}
}

type rig struct {
	env      Env
	out, err *bytes.Buffer
	cfg      string
}

func newRig(t *testing.T, api *fakeAPI, stdin string) *rig {
	t.Helper()
	r := &rig{out: &bytes.Buffer{}, err: &bytes.Buffer{}, cfg: filepath.Join(t.TempDir(), "sub", "config.json")}
	r.env = Env{
		Stdin: strings.NewReader(stdin), Stdout: r.out, Stderr: r.err, Getenv: func(string) string { return "" },
		Now: time.Now, Client: http.DefaultClient, ConfigAt: r.cfg,
		Sleep: func(ctx context.Context, d time.Duration) { time.Sleep(time.Millisecond) },
	}
	return r
}

func (r *rig) run(args ...string) int { return Run(args, r.env) }

func TestLoginChecksTheTokenAndSavesItPrivately(t *testing.T) {
	api := newAPI(t)
	r := newRig(t, api, token+"\n")
	if code := r.run("login", "--url", api.srv.URL); code != 0 {
		t.Fatalf("exit %d: %s", code, r.err)
	}
	raw, err := os.ReadFile(r.cfg)
	if err != nil || !strings.Contains(string(raw), token) {
		t.Fatalf("login not saved: %v", err)
	}
	if st, _ := os.Stat(r.cfg); st.Mode().Perm()&0o077 != 0 && os.PathSeparator == '/' {
		t.Fatalf("the saved token must be owner-only, got %v", st.Mode())
	}
	if strings.Contains(r.out.String(), token) {
		t.Fatal("the token must never be printed")
	}
	// Later commands use the saved login.
	r2 := newRig(t, api, "")
	r2.env.ConfigAt = r.cfg
	if code := r2.run("policy", "list"); code != 0 || !strings.Contains(r2.out.String(), "pii") {
		t.Fatalf("exit %d: %s %s", code, r2.out, r2.err)
	}
}

func TestLoginRefusesABadTokenAndBadInput(t *testing.T) {
	api := newAPI(t)
	r := newRig(t, api, "wrong\n")
	if code := r.run("login", "--url", api.srv.URL); code != 1 || !strings.Contains(r.err.String(), "login failed") {
		t.Fatalf("exit %d: %s", code, r.err)
	}
	if _, err := os.Stat(r.cfg); err == nil {
		t.Fatal("a failed login must save nothing")
	}
	for _, args := range [][]string{{"login"}, {"login", "--url", "ftp://x"}, {"login", "--url", "http://x", "--token", "t"}} {
		if code := newRig(t, api, token).run(args...); code != 2 {
			t.Errorf("%v: want exit 2, got %d", args, code)
		}
	}
	if code := newRig(t, api, "").run("login", "--url", api.srv.URL); code != 2 {
		t.Fatal("no token at all is a usage error")
	}
}

func TestNotLoggedInSaysHowToFixIt(t *testing.T) {
	r := newRig(t, nil, "")
	if code := r.run("policy", "list"); code != 1 || !strings.Contains(r.err.String(), "tg login") {
		t.Fatalf("%d %s", code, r.err)
	}
}

func TestEnvironmentVariablesWorkWithoutLogin(t *testing.T) {
	api := newAPI(t)
	r := newRig(t, api, "")
	r.env.Getenv = func(k string) string { return map[string]string{"TG_URL": api.srv.URL, "TG_TOKEN": token}[k] }
	if code := r.run("policy", "list"); code != 0 {
		t.Fatalf("%d %s", code, r.err)
	}
}

func loggedIn(t *testing.T, api *fakeAPI) *rig {
	t.Helper()
	r := newRig(t, api, token)
	if code := r.run("login", "--url", api.srv.URL); code != 0 {
		t.Fatal(r.err.String())
	}
	r.out.Reset()
	return r
}

func TestPolicyApplyFilesAndDirectories(t *testing.T) {
	api := newAPI(t)
	r := loggedIn(t, api)
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "a.yaml"), []byte("a: 1"), 0o600)
	os.WriteFile(filepath.Join(dir, "b.yml"), []byte("b: 2"), 0o600)
	os.WriteFile(filepath.Join(dir, "notes.txt"), []byte("ignore me"), 0o600)

	if code := r.run("policy", "apply", dir); code != 0 || strings.Count(r.out.String(), "now version") != 2 {
		t.Fatalf("exit %d: %s %s", code, r.out, r.err)
	}
	api.mu.Lock()
	keys := append([]string(nil), api.idemKeys...)
	api.mu.Unlock()
	last, prev := keys[len(keys)-1], keys[len(keys)-2]
	if last == "" || prev == "" || last == prev {
		t.Fatalf("every request needs its own idempotency key: %q", keys)
	}
	// Applying a file again must not replay an old answer: a fresh key each time lets the server say "unchanged".
	before := len(api.idemKeys)
	r.run("policy", "apply", filepath.Join(dir, "a.yaml"))
	r.run("policy", "apply", filepath.Join(dir, "a.yaml"))
	api.mu.Lock()
	again := api.idemKeys[before:]
	api.mu.Unlock()
	if len(again) != 2 || again[0] == again[1] {
		t.Fatalf("two applies of one file must use two keys: %q", again)
	}
}

func TestPolicyApplyShowsIssuesWithLineNumbersAndFailsTheRun(t *testing.T) {
	api := newAPI(t)
	r := loggedIn(t, api)
	f := filepath.Join(t.TempDir(), "bad.yaml")
	os.WriteFile(f, []byte("BROKEN"), 0o600)
	if code := r.run("policy", "apply", f); code != 1 {
		t.Fatalf("exit %d", code)
	}
	if !strings.Contains(r.err.String(), "line 4: action must be redact") || !strings.Contains(r.err.String(), "1 of 1 files failed") {
		t.Fatalf("%s", r.err)
	}
	for _, args := range [][]string{{"policy", "apply"}, {"policy", "apply", filepath.Join(t.TempDir(), "missing.yaml")}, {"policy", "apply", t.TempDir()}} {
		if code := r.run(args...); code == 0 {
			t.Errorf("%v must fail", args)
		}
	}
}

func TestPublish(t *testing.T) {
	api := newAPI(t)
	r := loggedIn(t, api)
	if code := r.run("publish", "-project", "support", "-env", "prod", "-enforce", "pii, refunds", "-unenforce", "old"); code != 0 {
		t.Fatalf("%d %s", code, r.err)
	}
	if !strings.Contains(r.out.String(), "bundle version 4") || !strings.Contains(r.out.String(), "1 enforced") {
		t.Fatalf("%s", r.out)
	}
	api.mu.Lock()
	body := api.bodies[len(api.bodies)-1]
	api.mu.Unlock()
	if !strings.Contains(body, `"enforce":["pii","refunds"]`) || !strings.Contains(body, `"unenforce":["old"]`) {
		t.Fatalf("body %s", body)
	}
	if code := r.run("publish", "-project", "support", "-env", "prod", "-enforce", "nope"); code != 1 || !strings.Contains(r.err.String(), "no rule called 'nope'") {
		t.Fatalf("%d %s", code, r.err)
	}
	if code := r.run("publish", "-project", "support"); code != 2 {
		t.Fatal("-env is required")
	}
}

func TestKeys(t *testing.T) {
	api := newAPI(t)
	r := loggedIn(t, api)
	if code := r.run("keys", "create", "-project", "support", "-env", "prod", "-name", "gw"); code != 0 {
		t.Fatalf("%d %s", code, r.err)
	}
	for _, want := range []string{"TG_SDK_KEY=tg_live_SECRETSECRETSECRET", "t-1", "e-1", "not shown again"} {
		if !strings.Contains(r.out.String(), want) {
			t.Errorf("create output is missing %q: %s", want, r.out)
		}
	}
	r.out.Reset()
	r.run("keys", "list", "-project", "support", "-env", "prod")
	if strings.Contains(r.out.String(), "SECRET") || !strings.Contains(r.out.String(), "active") || !strings.Contains(r.out.String(), "revoked") {
		t.Fatalf("%s", r.out)
	}
	r.run("keys", "revoke", "k-1")
	if !strings.Contains(api.last(), "POST /v1/keys/k-1/revoke") {
		t.Fatal(api.last())
	}
	if code := r.run("keys", "create", "-project", "support"); code != 2 {
		t.Fatal("missing flags are a usage error")
	}
	if code := r.run("keys", "nope"); code != 2 {
		t.Fatal("unknown subcommand is a usage error")
	}
}

func TestTailOncePrintsOldestFirstAndPassesFilters(t *testing.T) {
	api := newAPI(t)
	api.decisions = []map[string]any{decision(1, "allow", "enforce"), decision(2, "deny", "enforce"), decision(3, "redact", "shadow")}
	r := loggedIn(t, api)
	if code := r.run("tail", "-project", "support", "-env", "prod", "-once", "-tool", "email.send", "-outcome", "deny", "-n", "5"); code != 0 {
		t.Fatalf("%d %s", code, r.err)
	}
	for _, want := range []string{"tool=email.send", "outcome=deny", "limit=5", "project=support"} {
		if !strings.Contains(api.last(), want) {
			t.Errorf("the query is missing %s: %s", want, api.last())
		}
	}
	lines := strings.Split(strings.TrimSpace(r.out.String()), "\n")
	if len(lines) != 3 || !strings.Contains(lines[0], "ALLOW") || !strings.Contains(lines[2], "REDACT") || !strings.Contains(lines[2], "shadow: not enforced") {
		t.Fatalf("oldest first, shadow marked: %q", lines)
	}
	if !strings.Contains(lines[1], "pii@2") || !strings.Contains(lines[1], "PII_BLOCKED") || !strings.Contains(lines[1], "agent-1") {
		t.Fatalf("a line shows rule, version, reason and agent: %q", lines[1])
	}
}

func TestTailFollowsNewDecisionsWithoutRepeating(t *testing.T) {
	api := newAPI(t)
	api.decisions = []map[string]any{decision(1, "allow", "enforce")}
	r := loggedIn(t, api)
	ctx, cancel := context.WithCancel(context.Background())
	old := notifyContext
	notifyContext = func() (context.Context, context.CancelFunc) { return ctx, cancel }
	defer func() { notifyContext = old }()

	polls := 0
	r.env.Sleep = func(c context.Context, d time.Duration) {
		polls++
		api.mu.Lock()
		switch polls {
		case 1:
			api.decisions = append(api.decisions, decision(2, "deny", "enforce"))
		case 2:
			api.decisions = append(api.decisions, decision(3, "allow", "enforce"))
		case 4:
			cancel()
		}
		api.mu.Unlock()
	}
	if code := r.run("tail", "-project", "support", "-env", "prod"); code != 0 {
		t.Fatalf("%d %s", code, r.err)
	}
	out := r.out.String()
	if strings.Count(out, "\n") != 3 || strings.Count(out, "DENY") != 1 {
		t.Fatalf("each decision exactly once, in order:\n%s", out)
	}
	if !strings.Contains(api.last(), "after_id=") {
		t.Fatalf("the tail asks for newer rows, looking a little way back: %s", api.last())
	}
}

func TestTailWithNothingYet(t *testing.T) {
	api := newAPI(t)
	r := loggedIn(t, api)
	if code := r.run("tail", "-project", "p", "-env", "prod", "-once"); code != 0 || !strings.Contains(r.out.String(), "No decisions yet") {
		t.Fatalf("%d %s", code, r.out)
	}
	if code := r.run("tail", "-project", "p", "-env", "prod", "-n", "0"); code != 2 {
		t.Fatal("-n out of range is a usage error")
	}
}

func TestHelpVersionAndUnknownCommands(t *testing.T) {
	r := newRig(t, nil, "")
	if code := r.run(); code != 0 || !strings.Contains(r.out.String(), "tg login") {
		t.Fatal("no arguments shows help")
	}
	r.out.Reset()
	if code := r.run("version"); code != 0 || !strings.Contains(r.out.String(), "tg") {
		t.Fatal("version")
	}
	if code := r.run("frobnicate"); code != 2 || !strings.Contains(r.err.String(), "tg help") {
		t.Fatalf("%d %s", code, r.err)
	}
	if code := r.run("policy"); code != 2 {
		t.Fatal("policy alone is a usage error")
	}
}

func TestAnUnreachableServerIsExplainedNotCrashed(t *testing.T) {
	r := newRig(t, nil, "")
	r.env.Getenv = func(k string) string { return map[string]string{"TG_URL": "http://127.0.0.1:1", "TG_TOKEN": token}[k] }
	if code := r.run("policy", "list"); code != 1 || !strings.Contains(r.err.String(), "cannot reach") {
		t.Fatalf("%d %s", code, r.err)
	}
}

func TestTailNeverPrintsControlCharacters(t *testing.T) {
	api := newAPI(t)
	nasty := decision(1, "deny", "enforce")
	nasty["tool"] = "evil\x1b[2J\x1b[Hfake"
	nasty["agentId"] = "a\r\nb"
	api.decisions = []map[string]any{nasty}
	r := loggedIn(t, api)
	r.run("tail", "-project", "p", "-env", "prod", "-once")
	out := r.out.String()
	if strings.ContainsAny(out, "\x1b\r") || strings.Count(out, "\n") != 1 {
		t.Fatalf("a hostile tool name must not move the cursor or add lines: %q", out)
	}
	if !strings.Contains(out, "evil[2J[Hfake") {
		t.Fatalf("the readable part stays: %q", out)
	}
}

func TestTailCatchesARowThatWasCommittedLate(t *testing.T) {
	api := newAPI(t)
	api.decisions = []map[string]any{decision(1, "allow", "enforce"), decision(5, "allow", "enforce")}
	r := loggedIn(t, api)
	ctx, cancel := context.WithCancel(context.Background())
	old := notifyContext
	notifyContext = func() (context.Context, context.CancelFunc) { return ctx, cancel }
	defer func() { notifyContext = old }()

	polls := 0
	r.env.Sleep = func(c context.Context, d time.Duration) {
		polls++
		api.mu.Lock()
		switch polls {
		case 1:
			// Id 3 was handed out before id 5 but committed after it. A tail that only asks for ids above 5 loses it.
			api.decisions = append(api.decisions, decision(3, "deny", "enforce"))
		case 3:
			cancel()
		}
		api.mu.Unlock()
	}
	r.run("tail", "-project", "p", "-env", "prod")
	out := r.out.String()
	if strings.Count(out, "DENY") != 1 {
		t.Fatalf("the late row must appear once:\n%s", out)
	}
	if strings.Count(out, "ALLOW") != 2 {
		t.Fatalf("rows already shown must not be shown again:\n%s", out)
	}
}

const rolloutJSON = `{"id":"r-1","policyKey":"pii","env":"prod","status":"canary","fromVersion":1,"toVersion":2,"stepIndex":1,"steps":["shadow",5,100],"agentsOnNew":500,"agentsTotal":10000,` +
	`"gates":[{"metric":"block_rate_delta","status":"waiting","value":null,"limit":2,"unit":"pt"},{"metric":"p99_latency_ms_delta","status":"pass","value":0.7,"limit":2,"unit":"ms"}]}`

func TestRollouts(t *testing.T) {
	api := newAPI(t)
	r := loggedIn(t, api)
	if code := r.run("rollout", "start", "-rule", "pii", "-version", "2", "-env", "prod", "-steps", "shadow,5%,100"); code != 0 {
		t.Fatalf("%d %s", code, r.err)
	}
	api.mu.Lock()
	body := api.bodies[len(api.bodies)-1]
	api.mu.Unlock()
	if !strings.Contains(body, `"steps":["shadow",5,100]`) || !strings.Contains(body, `"policyKey":"pii"`) {
		t.Fatalf("body %s", body)
	}
	for _, want := range []string{"canary at 5%", "500 of 10000 agents", "no data yet", "0.7 ms"} {
		if !strings.Contains(r.out.String(), want) {
			t.Fatalf("missing %q in %s", want, r.out)
		}
	}
	for _, action := range []string{"pause", "resume", "rollback", "promote"} {
		if code := r.run("rollout", action, "r-1"); code != 0 {
			t.Fatalf("%s: %d %s", action, code, r.err)
		}
		if got := api.last(); got != "POST /v1/rollouts/r-1:"+action {
			t.Fatalf("%s", got)
		}
	}
	if code := r.run("rollout", "status", "r-1"); code != 0 || api.last() != "GET /v1/rollouts/r-1" {
		t.Fatalf("%d %s", code, api.last())
	}
	if code := r.run("rollout", "list", "-env", "prod"); code != 0 || api.last() != "GET /v1/rollouts?env=prod" {
		t.Fatalf("%d %s", code, api.last())
	}
	if code := r.run("rollout", "status", "missing"); code != 1 || !strings.Contains(r.err.String(), "no such rollout") {
		t.Fatalf("%d %s", code, r.err)
	}
	for _, bad := range [][]string{{"rollout"}, {"rollout", "start"}, {"rollout", "start", "-rule", "x", "-version", "2", "-env", "prod", "-steps", "fast"}, {"rollout", "pause"}, {"rollout", "dance"}, {"rollout", "list"}} {
		if code := r.run(bad...); code != 2 {
			t.Fatalf("%v gave %d", bad, code)
		}
	}
}

func TestRolloutImpact(t *testing.T) {
	api := newAPI(t)
	r := loggedIn(t, api)
	if code := r.run("rollout", "impact", "r-1"); code != 0 || api.last() != "GET /v1/rollouts/r-1/impact" {
		t.Fatalf("%d %s %s", code, api.last(), r.err)
	}
	for _, want := range []string{"10 calls checked by both versions, 3 decided differently: 3 newly blocked", "billing-agent", "allowed -> blocked", "(answer)"} {
		if !strings.Contains(r.out.String(), want) {
			t.Fatalf("missing %q in %s", want, r.out)
		}
	}
	if strings.Contains(r.out.String(), "\x1b") {
		t.Fatal("a control character from an agent name reached the terminal")
	}
	r.out.Reset()
	if code := r.run("rollout", "impact", "r-empty"); code != 0 || !strings.Contains(r.out.String(), "No calls have been checked by both versions") {
		t.Fatalf("%d %s", code, r.out)
	}
	if code := r.run("rollout", "impact"); code != 2 {
		t.Fatalf("%d", code)
	}
}
