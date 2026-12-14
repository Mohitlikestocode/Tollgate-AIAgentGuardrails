package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tollgate/tollgate/services/compiler"
	"github.com/tollgate/tollgate/services/evaluator"
	"github.com/tollgate/tollgate/services/relay"
)

const secret = "gateway-test-secret-0123456789"

type checker struct {
	ev *evaluator.Evaluator
	b  *compiler.Bundle
}

func (c checker) Check(call evaluator.Call) evaluator.Result { return c.ev.Evaluate(c.b, call) }

func enforce(key string, s compiler.Spec) compiler.Item {
	return compiler.Item{Key: key, Baseline: &compiler.VersionRef{Version: 1, Spec: s}, Mode: compiler.ModeEnforce}
}

func tools(names ...string) compiler.AppliesTo { return compiler.AppliesTo{Tools: names} }

func piiRequest() compiler.Item {
	return enforce("pii-in", compiler.Spec{Type: compiler.TypeContentRule, Detectors: []string{"email_address"}, Action: "redact",
		AppliesTo: compiler.AppliesTo{Tools: []string{"email.send"}, Phase: "request"}, FailureMode: "closed"})
}

func piiResponse() compiler.Item {
	return enforce("pii-out", compiler.Spec{Type: compiler.TypeContentRule, Detectors: []string{"email_address"}, Action: "redact",
		AppliesTo: compiler.AppliesTo{Tools: []string{"crm.lookup"}, Phase: "response"}, FailureMode: "closed"})
}

func injectionBlock() compiler.Item {
	return enforce("no-secrets", compiler.Spec{Type: compiler.TypeContentRule, Detectors: []string{"api_key"}, Action: "deny",
		AppliesTo: compiler.AppliesTo{Tools: []string{"web.fetch"}, Phase: "response"}, FailureMode: "closed"})
}

func refundPerm() compiler.Item {
	return enforce("refunds", compiler.Spec{Type: compiler.TypeToolPermission, FailureMode: "closed", AppliesTo: tools("crm.refund"),
		Cedar: `permit (principal in Tollgate::AgentGroup::"support-agents", action == Tollgate::Action::"call_tool", resource == Tollgate::Tool::"crm.refund") when { context.args.amount.lessThanOrEqual(decimal("5000.00")) };`})
}

// upstream is a fake tool server. It records what it received and answers with whatever the test sets.
type upstream struct {
	mu      sync.Mutex
	calls   int
	lastRaw []byte
	lastHdr http.Header
	handler func(w http.ResponseWriter, body []byte)
}

func (u *upstream) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	u.mu.Lock()
	u.calls++
	u.lastRaw, u.lastHdr = body, r.Header.Clone()
	h := u.handler
	u.mu.Unlock()
	if h != nil {
		h(w, body)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Mcp-Session-Id", "sess-1")
	_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":{"content":[{"type":"text","text":"ok"}]}}`))
}

func (u *upstream) count() int { u.mu.Lock(); defer u.mu.Unlock(); return u.calls }

type rig struct {
	gw  *httptest.Server
	up  *upstream
	srv *Server
}

func newRig(t *testing.T, items ...compiler.Item) *rig {
	t.Helper()
	up := &upstream{}
	us := httptest.NewServer(up)
	t.Cleanup(us.Close)
	srv := &Server{
		Upstreams:   map[string]Upstream{"toolbox": {URL: us.URL, Headers: map[string]string{"X-Upstream-Key": "up-secret"}, ToolGroups: map[string][]string{"records.delete": {"destructive"}}}},
		AgentSecret: secret,
		Checker:     checker{ev: evaluator.New(nil), b: &compiler.Bundle{Items: items}},
		Log:         slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelError})),
	}
	gw := httptest.NewServer(srv.Handler())
	t.Cleanup(gw.Close)
	return &rig{gw: gw, up: up, srv: srv}
}

func (r *rig) post(t *testing.T, body string, mutate func(*http.Request)) (*http.Response, []byte) {
	t.Helper()
	req, _ := http.NewRequest("POST", r.gw.URL+"/mcp/toolbox", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	SignRequest(req, secret, "agent-1", []string{"support-agents"})
	if mutate != nil {
		mutate(req)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return res, b
}

func callBody(tool string, args map[string]any) string {
	b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]any{"name": tool, "arguments": args}})
	return string(b)
}

func errorOf(t *testing.T, body []byte) (code int, reason string) {
	t.Helper()
	var m struct {
		Error struct {
			Code int
			Data struct{ Reason string }
		}
	}
	if err := json.Unmarshal(body, &m); err != nil {
		t.Fatalf("not JSON: %s", body)
	}
	return m.Error.Code, m.Error.Data.Reason
}

func TestIdentityIsRequiredAndSigned(t *testing.T) {
	r := newRig(t)
	cases := map[string]func(*http.Request){
		"no identity":       func(q *http.Request) { q.Header.Del(HeaderAgent); q.Header.Del(HeaderSignature) },
		"bad signature":     func(q *http.Request) { q.Header.Set(HeaderSignature, strings.Repeat("0", 64)) },
		"claims a group":    func(q *http.Request) { q.Header.Set(HeaderGroups, "support-agents,admins") },
		"changes agent":     func(q *http.Request) { q.Header.Set(HeaderAgent, "agent-2") },
		"signature not hex": func(q *http.Request) { q.Header.Set(HeaderSignature, "zz") },
	}
	for name, mutate := range cases {
		if res, _ := r.post(t, callBody("x", nil), mutate); res.StatusCode != 401 {
			t.Errorf("%s: want 401, got %d", name, res.StatusCode)
		}
	}
	if r.up.count() != 0 {
		t.Fatal("an unauthenticated call must never reach the tool server")
	}
	other := &Server{AgentSecret: ""}
	req, _ := http.NewRequest("POST", "http://x/mcp/toolbox", nil)
	SignRequest(req, "", "a", nil)
	if _, err := identify(req, other.AgentSecret, time.Now()); err == nil {
		t.Fatal("an empty secret must never authenticate anyone")
	}
}

func TestAllowedCallPassesThroughAndHidesTheAgentsCredentials(t *testing.T) {
	r := newRig(t)
	res, body := r.post(t, callBody("crm.lookup", map[string]any{"id": 7}), func(q *http.Request) { q.Header.Set("Authorization", "Bearer agent-private") })
	if res.StatusCode != 200 || !strings.Contains(string(body), `"text":"ok"`) {
		t.Fatalf("%d %s", res.StatusCode, body)
	}
	if res.Header.Get("Mcp-Session-Id") != "sess-1" {
		t.Fatal("the session id from the tool server must reach the agent")
	}
	h := r.up.lastHdr
	if h.Get("Authorization") != "" || h.Get(HeaderAgent) != "" || h.Get(HeaderSignature) != "" || h.Get(HeaderGroups) != "" || h.Get(HeaderTimestamp) != "" {
		t.Fatalf("the tool server must not see the agent's credentials or identity headers: %v", h)
	}
	if h.Get("X-Upstream-Key") != "up-secret" {
		t.Fatal("the gateway adds the tool server's own key")
	}
}

func TestPermissionDenialNeverReachesTheToolServer(t *testing.T) {
	r := newRig(t, refundPerm())
	_, body := r.post(t, callBody("crm.refund", map[string]any{"amount": 9000}), nil)
	code, reason := errorOf(t, body)
	if code != CodeBlocked || reason != evaluator.ReasonPermissionDenied {
		t.Fatalf("code %d reason %q in %s", code, reason, body)
	}
	if !strings.Contains(string(body), `"id":1`) || !strings.Contains(string(body), "refunds") {
		t.Fatalf("the answer must carry the request id and the rule: %s", body)
	}
	if r.up.count() != 0 {
		t.Fatal("a denied call must not be forwarded")
	}
	// Whole numbers and decimals are compared the same way, so both pass when they are within the limit.
	for _, amount := range []string{"4000", "4000.5", "49.99"} {
		before := r.up.count()
		_, body = r.post(t, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"crm.refund","arguments":{"amount":`+amount+`}}}`, nil)
		if r.up.count() != before+1 || !strings.Contains(string(r.up.lastRaw), `"amount":`+amount) {
			t.Fatalf("an allowed refund of %s must be forwarded with the number intact: %s %s", amount, r.up.lastRaw, body)
		}
	}
	// An amount that is not a number cannot be compared: the rule fails closed.
	before := r.up.count()
	_, body = r.post(t, callBody("crm.refund", map[string]any{"amount": "lots"}), nil)
	if _, reason := errorOf(t, body); reason != evaluator.ReasonFailClosed || r.up.count() != before {
		t.Fatalf("a non-numeric amount must fail closed: %s", body)
	}
}

func TestRequestRedactionRewritesWhatTheToolServerReceives(t *testing.T) {
	r := newRig(t, piiRequest())
	r.post(t, callBody("email.send", map[string]any{"to": "bob@example.com", "n": 5}), nil)
	var got struct {
		Params struct{ Arguments map[string]any }
	}
	if err := json.Unmarshal(r.up.lastRaw, &got); err != nil {
		t.Fatal(err)
	}
	if got.Params.Arguments["to"] != "[REDACTED:email_address]" || got.Params.Arguments["n"] != float64(5) {
		t.Fatalf("the tool server saw %s", r.up.lastRaw)
	}
	if !strings.Contains(string(r.up.lastRaw), `"id":1`) || !strings.Contains(string(r.up.lastRaw), `"method":"tools/call"`) {
		t.Fatalf("the rest of the message must be unchanged: %s", r.up.lastRaw)
	}
}

func TestResponseIsScannedInJSONAndStreams(t *testing.T) {
	leak := `{"jsonrpc":"2.0","id":1,"result":{"content":[{"type":"text","text":"owner: bob@example.com"}],"structuredContent":{"email":"x@y.io"}}}`
	r := newRig(t, piiResponse())
	r.up.handler = func(w http.ResponseWriter, _ []byte) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(leak))
	}
	_, body := r.post(t, callBody("crm.lookup", nil), nil)
	if strings.Contains(string(body), "@") || strings.Count(string(body), "[REDACTED:email_address]") != 2 {
		t.Fatalf("both addresses must be redacted: %s", body)
	}

	r.up.handler = func(w http.ResponseWriter, _ []byte) {
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, "event: message\nid: 1\ndata: {\"jsonrpc\":\"2.0\",\"method\":\"notifications/progress\",\"params\":{\"note\":\"a@b.co\"}}\n\n")
		io.WriteString(w, "event: message\ndata: "+leak+"\n\n")
	}
	res, body := r.post(t, callBody("crm.lookup", nil), nil)
	if !strings.HasPrefix(res.Header.Get("Content-Type"), "text/event-stream") {
		t.Fatal("a stream must stay a stream")
	}
	s := string(body)
	if strings.Contains(s, "bob@example.com") || strings.Contains(s, "x@y.io") {
		t.Fatalf("the answer in the stream must be redacted: %s", s)
	}
	if strings.Contains(s, "a@b.co") || !strings.Contains(s, "notifications/progress") {
		t.Fatalf("a progress notice is scanned too: it is delivered, with its personal data redacted: %s", s)
	}
	if !strings.Contains(s, "event: message") || !strings.Contains(s, "id: 1") {
		t.Fatalf("event fields must survive: %s", s)
	}
}

func TestAResponseThatBreaksARuleBecomesAnError(t *testing.T) {
	r := newRig(t, injectionBlock())
	r.up.handler = func(w http.ResponseWriter, _ []byte) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":{"content":[{"type":"text","text":"your key is tg_live_abcdefghijklmnop1234"}]}}`))
	}
	_, body := r.post(t, callBody("web.fetch", map[string]any{"url": "https://x"}), nil)
	code, reason := errorOf(t, body)
	if code != CodeBlocked || reason != evaluator.ReasonPIIBlocked || strings.Contains(string(body), "tg_live_") {
		t.Fatalf("%d %q %s", code, reason, body)
	}
}

func TestOtherMessagesAndBatchesAreHandledSafely(t *testing.T) {
	r := newRig(t, refundPerm())
	list := `{"jsonrpc":"2.0","id":9,"method":"tools/list"}`
	if res, body := r.post(t, list, nil); res.StatusCode != 200 || r.up.count() != 1 || string(r.up.lastRaw) != list || !strings.Contains(string(body), "ok") {
		t.Fatal("tools/list must pass through untouched")
	}
	batch := `[` + callBody("crm.refund", map[string]any{"amount": 99999}) + `,{"jsonrpc":"2.0","id":2,"method":"ping"}]`
	before := r.up.count()
	_, body := r.post(t, batch, nil)
	if c, _ := errorOf(t, body); c != CodeInvalidRequest || r.up.count() != before {
		t.Fatalf("a batch with a tools/call must be refused: %s", body)
	}
	harmless := `[{"jsonrpc":"2.0","id":2,"method":"ping"}]`
	r.post(t, harmless, nil)
	if r.up.count() != before+1 {
		t.Fatal("a batch with no tools/call passes through")
	}
	if res, _ := r.post(t, "{nope", nil); res.StatusCode != 400 {
		t.Fatal("garbage must be 400")
	}
	if _, body := r.post(t, `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{}}`, nil); !strings.Contains(string(body), "tool name") {
		t.Fatalf("a tools/call with no name is refused: %s", body)
	}
}

func TestUnknownServerAndUnreachableServer(t *testing.T) {
	r := newRig(t)
	req, _ := http.NewRequest("POST", r.gw.URL+"/mcp/nope", strings.NewReader("{}"))
	SignRequest(req, secret, "a", nil)
	res, _ := http.DefaultClient.Do(req)
	if res.StatusCode != 404 {
		t.Fatalf("unknown server: %d", res.StatusCode)
	}
	r.srv.Upstreams["toolbox"] = Upstream{URL: "http://127.0.0.1:1"}
	_, body := r.post(t, callBody("x", nil), nil)
	if !strings.Contains(string(body), `"error":"upstream_unavailable"`) || !strings.Contains(string(body), `"id":1`) || strings.Contains(string(body), `"reason"`) {
		t.Fatalf("a fault is not a rule verdict, so it has no reason code: %s", body)
	}
}

func TestServerStreamIsOffByDefault(t *testing.T) {
	r := newRig(t)
	get := func() int {
		req, _ := http.NewRequest("GET", r.gw.URL+"/mcp/toolbox", nil)
		SignRequest(req, secret, "a", nil)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		return res.StatusCode
	}
	if get() != 405 || r.up.count() != 0 {
		t.Fatal("GET must be 405 by default")
	}
	r.srv.AllowServerStream = true
	r.up.handler = func(w http.ResponseWriter, _ []byte) { w.Header().Set("Content-Type", "text/event-stream") }
	if get() != 200 {
		t.Fatal("when switched on, GET is forwarded")
	}
}

func TestLimits(t *testing.T) {
	r := newRig(t)
	if res, _ := r.post(t, `{"jsonrpc":"2.0","id":1,"method":"x","params":{"p":"`+strings.Repeat("a", maxRequestBytes)+`"}}`, nil); res.StatusCode != 413 {
		t.Fatalf("a huge request must be 413, got %d", res.StatusCode)
	}
	r.up.handler = func(w http.ResponseWriter, _ []byte) {
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"jsonrpc":"2.0","id":1,"result":{"t":"`+strings.Repeat("a", maxResponseBytes)+`"}}`)
	}
	_, body := r.post(t, callBody("crm.lookup", nil), nil)
	if code, reason := errorOf(t, body); code != CodeBlocked || reason != evaluator.ReasonFailClosed {
		t.Fatalf("an answer too big to check must be refused, not passed: %.200s", body)
	}
}

type panicChecker struct{}

func (panicChecker) Check(evaluator.Call) evaluator.Result { panic("boom") }

func TestACheckerPanicNeverLetsACallThrough(t *testing.T) {
	r := newRig(t)
	r.srv.Checker = panicChecker{}
	_, body := r.post(t, callBody("x", nil), nil)
	if code, reason := errorOf(t, body); code != CodeInternal || reason != evaluator.ReasonFailClosed || r.up.count() != 0 {
		t.Fatalf("%s", body)
	}
}

func TestTraceIDComesFromTraceparentOrIsMadeUp(t *testing.T) {
	req, _ := http.NewRequest("POST", "http://x", nil)
	req.Header.Set("traceparent", "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01")
	if traceID(req) != "4bf92f3577b34da6a3ce929d0e0e4736" {
		t.Fatal("must take the trace id from traceparent")
	}
	req.Header.Set("traceparent", "garbage")
	a, b := traceID(req), traceID(req)
	if len(a) != 32 || a == b {
		t.Fatalf("otherwise make up a fresh 32 character id each time: %q %q", a, b)
	}
}

func TestCallsSharingATraceGetTheirOwnID(t *testing.T) {
	req, _ := http.NewRequest("POST", "http://x", nil)
	req.Header.Set("traceparent", "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01")
	a, b := callID(req), callID(req)
	if a == b || len(a) > 64 || !strings.HasPrefix(a, "4bf92f3577b34da6a3ce929d0e0e4736.") || !strings.HasPrefix(b, "4bf92f3577b34da6a3ce929d0e0e4736.") {
		t.Fatalf("%q %q", a, b)
	}
}

func TestDecisionsAreReported(t *testing.T) {
	var mu sync.Mutex
	var got []relay.DecisionEvent
	relaySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in struct{ Decisions []relay.DecisionEvent }
		_ = json.NewDecoder(r.Body).Decode(&in)
		mu.Lock()
		got = append(got, in.Decisions...)
		mu.Unlock()
		w.WriteHeader(202)
	}))
	defer relaySrv.Close()

	rep := NewReporter(relaySrv.URL, "tg_live_x", 100, 20*time.Millisecond, nil)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { rep.Run(ctx); close(done) }()

	r := newRig(t, refundPerm(), piiRequest())
	r.srv.Reporter = rep
	r.post(t, callBody("crm.refund", map[string]any{"amount": 9000}), func(q *http.Request) {
		q.Header.Set("traceparent", "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01")
	})
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		n := len(got)
		mu.Unlock()
		if n > 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	<-done
	mu.Lock()
	defer mu.Unlock()
	if len(got) != 1 {
		t.Fatalf("want one decision, got %+v", got)
	}
	d := got[0]
	if d.Tool != "crm.refund" || d.Outcome != "deny" || d.Reason != evaluator.ReasonPermissionDenied || d.AgentID != "agent-1" || !strings.HasPrefix(d.TraceID, "4bf92f3577b34da6a3ce929d0e0e4736.") || d.Rule != "refunds" {
		t.Fatalf("%+v", d)
	}
	raw, _ := json.Marshal(d)
	if strings.Contains(string(raw), "9000") {
		t.Fatal("a decision must not carry the call's arguments")
	}
}

func TestReporterNeverBlocksDropsOldestAndRetries(t *testing.T) {
	fail := true
	var mu sync.Mutex
	var batches [][]relay.DecisionEvent
	relaySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if fail {
			w.WriteHeader(503)
			return
		}
		var in struct{ Decisions []relay.DecisionEvent }
		_ = json.NewDecoder(r.Body).Decode(&in)
		batches = append(batches, in.Decisions)
		w.WriteHeader(202)
	}))
	defer relaySrv.Close()
	rep := NewReporter(relaySrv.URL, "k", 5, 10*time.Millisecond, slog.New(slog.NewTextHandler(io.Discard, nil)))

	// Not running yet: filling the queue past its size must not block.
	start := time.Now()
	for i := 0; i < 50; i++ {
		rep.Record(relay.DecisionEvent{AgentID: "a", Version: i})
	}
	if time.Since(start) > time.Second || rep.Dropped() != 45 {
		t.Fatalf("recording must not block and must drop the oldest: dropped %d", rep.Dropped())
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { rep.Run(ctx); close(done) }()
	time.Sleep(150 * time.Millisecond) // failing: events must be kept
	mu.Lock()
	fail = false
	mu.Unlock()
	deadline := time.Now().Add(3 * time.Second)
	for rep.Sent() < 5 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	<-done
	if rep.Sent() != 5 {
		t.Fatalf("the five newest must arrive after the relay recovers, sent %d", rep.Sent())
	}
	mu.Lock()
	defer mu.Unlock()
	if batches[0][0].Version != 45 {
		t.Fatalf("the oldest were dropped, so the first delivered is v45, got %d", batches[0][0].Version)
	}
}

func TestReporterDropsABatchTheRelayWillNeverTake(t *testing.T) {
	var calls int
	var mu sync.Mutex
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		calls++
		mu.Unlock()
		w.WriteHeader(400)
	}))
	defer srv.Close()
	rep := NewReporter(srv.URL, "k", 10, 10*time.Millisecond, slog.New(slog.NewTextHandler(io.Discard, nil)))
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { rep.Run(ctx); close(done) }()
	rep.Record(relay.DecisionEvent{AgentID: "a"})
	time.Sleep(300 * time.Millisecond)
	cancel()
	<-done
	mu.Lock()
	defer mu.Unlock()
	if calls != 1 || rep.Dropped() != 1 {
		t.Fatalf("a refused batch is dropped once, not retried forever: %d calls, %d dropped", calls, rep.Dropped())
	}
}

func TestHealth(t *testing.T) {
	r := newRig(t)
	r.srv.BundleVersion = func() uint64 { return 7 }
	res, err := http.Get(r.gw.URL + "/healthz")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	if !bytes.Contains(b, []byte(`"bundleVersion":7`)) {
		t.Fatalf("%s", b)
	}
}

// contentRuleForTool is a rule that redacts emails in the arguments of any tool matching the pattern.
func contentRuleForTool(pattern string) compiler.Spec {
	return compiler.Spec{Type: compiler.TypeContentRule, Detectors: []string{"email_address"}, Action: "redact",
		AppliesTo: compiler.AppliesTo{Tools: []string{pattern}, Phase: "request"}, FailureMode: "closed"}
}

// contextUntil returns a context that ends when ch is closed.
func contextUntil(ch <-chan struct{}) context.Context {
	ctx, cancel := context.WithCancel(context.Background())
	go func() { <-ch; cancel() }()
	return ctx
}
