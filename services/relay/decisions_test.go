package relay

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

type fakeSink struct {
	got  []DecisionEvent
	p    Principal
	fail bool
}

func (f *fakeSink) InsertDecisions(_ context.Context, p Principal, e []DecisionEvent, _ time.Time) error {
	if f.fail {
		return context.DeadlineExceeded
	}
	f.p, f.got = p, append(f.got, e...)
	return nil
}

func good() DecisionEvent {
	return DecisionEvent{AgentID: "agent-1", Tool: "email.send", Phase: "request", Rule: "pii", Version: 2, Mode: "enforce", Outcome: "redact", Reason: "PII_REDACTED", LatencyUS: 40, TraceID: "abc"}
}

func postDecisions(t *testing.T, srv *httptest.Server, key string, body any) (*http.Response, map[string]any) {
	t.Helper()
	raw, _ := json.Marshal(body)
	if s, ok := body.(string); ok {
		raw = []byte(s)
	}
	req, _ := http.NewRequest("POST", srv.URL+"/v1/decisions", bytes.NewReader(raw))
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { res.Body.Close() })
	var out map[string]any
	_ = json.NewDecoder(res.Body).Decode(&out)
	return res, out
}

func withSink(t *testing.T) (*httptest.Server, *fakeSink) {
	t.Helper()
	sink := &fakeSink{}
	rs := NewServer(&fakeStore{}, NewHub(0), Config{})
	rs.Sink = sink
	srv := httptest.NewServer(rs.Handler())
	t.Cleanup(srv.Close)
	return srv, sink
}

func TestDecisionsAreAcceptedForTheKeysOwnEnvironment(t *testing.T) {
	srv, sink := withSink(t)
	res, out := postDecisions(t, srv, goodKey, map[string]any{"decisions": []DecisionEvent{good(), good()}})
	if res.StatusCode != 202 || out["accepted"] != float64(2) || out["rejected"] != float64(0) {
		t.Fatalf("want 202 with 2 accepted, got %d %v", res.StatusCode, out)
	}
	if len(sink.got) != 2 || sink.p.EnvironmentID != "env1" || sink.p.TenantID != "t1" {
		t.Fatalf("decisions must be stored for the key's own tenant and environment: %+v %+v", sink.p, sink.got)
	}
}

func TestDecisionsNeedAKeyAndASink(t *testing.T) {
	srv, _ := withSink(t)
	if res, _ := postDecisions(t, srv, "", map[string]any{"decisions": []DecisionEvent{good()}}); res.StatusCode != 401 {
		t.Fatalf("no key: %d", res.StatusCode)
	}
	plain := httptest.NewServer(NewServer(&fakeStore{}, NewHub(0), Config{}).Handler())
	defer plain.Close()
	if res, _ := postDecisions(t, plain, goodKey, map[string]any{"decisions": []DecisionEvent{good()}}); res.StatusCode != 501 {
		t.Fatalf("no sink: %d", res.StatusCode)
	}
}

func TestARequestWithNothingValidIsRefused(t *testing.T) {
	srv, sink := withSink(t)
	mut := func(f func(*DecisionEvent)) DecisionEvent { e := good(); f(&e); return e }
	bad := map[string]any{
		"empty batch":      map[string]any{"decisions": []DecisionEvent{}},
		"not an object":    `[1,2]`,
		"not json":         `{nope`,
		"unknown field":    `{"decisions":[],"tenantId":"someone-else"}`,
		"too many":         map[string]any{"decisions": make([]DecisionEvent, MaxDecisionBatch+1)},
		"no agent":         map[string]any{"decisions": []DecisionEvent{mut(func(e *DecisionEvent) { e.AgentID = "" })}},
		"bad phase":        map[string]any{"decisions": []DecisionEvent{mut(func(e *DecisionEvent) { e.Phase = "during" })}},
		"bad mode":         map[string]any{"decisions": []DecisionEvent{mut(func(e *DecisionEvent) { e.Mode = "maybe" })}},
		"bad outcome":      map[string]any{"decisions": []DecisionEvent{mut(func(e *DecisionEvent) { e.Outcome = "block" })}},
		"negative latency": map[string]any{"decisions": []DecisionEvent{mut(func(e *DecisionEvent) { e.LatencyUS = -1 })}},
		"negative version": map[string]any{"decisions": []DecisionEvent{mut(func(e *DecisionEvent) { e.Version = -1 })}},
		"client sets time": `{"decisions":[{"agentId":"a","time":"2020-01-01T00:00:00Z"}]}`,
	}
	for name, body := range bad {
		if res, _ := postDecisions(t, srv, goodKey, body); res.StatusCode != 400 {
			t.Errorf("%s: want 400, got %d", name, res.StatusCode)
		}
	}
	if len(sink.got) != 0 {
		t.Fatalf("a refused request must store nothing, stored %d", len(sink.got))
	}
	big := `{"decisions":[{"agentId":"` + strings.Repeat("a", 2<<20) + `"}]}`
	if res, _ := postDecisions(t, srv, goodKey, big); res.StatusCode != 413 {
		t.Errorf("a huge body must be 413, got %d", res.StatusCode)
	}
}

func TestOneBadEventDoesNotCostTheGoodOnes(t *testing.T) {
	srv, sink := withSink(t)
	badMode := good()
	badMode.Mode = "maybe"
	res, out := postDecisions(t, srv, goodKey, map[string]any{"decisions": []DecisionEvent{good(), badMode, good()}})
	if res.StatusCode != 202 || out["accepted"] != float64(2) || out["rejected"] != float64(1) || len(sink.got) != 2 {
		t.Fatalf("the two good events must be kept: %d %v stored %d", res.StatusCode, out, len(sink.got))
	}
}

func TestNamesFromOutsideAreCleanedNotTrusted(t *testing.T) {
	srv, sink := withSink(t)
	nasty := good()
	nasty.Tool = "email\x00.send\x1b[2J" + strings.Repeat("x", 400) // NUL would wedge Postgres, escape codes would spoof a terminal
	nasty.AgentID = "agent\r\n-1 "
	res, _ := postDecisions(t, srv, goodKey, map[string]any{"decisions": []DecisionEvent{nasty}})
	if res.StatusCode != 202 || len(sink.got) != 1 {
		t.Fatalf("a hostile name is cleaned and accepted: %d", res.StatusCode)
	}
	e := sink.got[0]
	if strings.ContainsAny(e.Tool+e.AgentID, "\x00\x1b\r\n ") {
		t.Fatalf("control characters must be gone: %q %q", e.Tool, e.AgentID)
	}
	if len([]rune(e.Tool)) != 200 || !strings.HasPrefix(e.Tool, "email.send[2J") {
		t.Fatalf("the name must be cut to 200 characters: %q", e.Tool)
	}
	if e.AgentID != "agent-1" {
		t.Fatalf("agent id %q", e.AgentID)
	}
}

func TestAStorageFailureIsRetryable(t *testing.T) {
	srv, sink := withSink(t)
	sink.fail = true
	res, _ := postDecisions(t, srv, goodKey, map[string]any{"decisions": []DecisionEvent{good()}})
	if res.StatusCode != 503 || res.Header.Get("Retry-After") == "" {
		t.Fatalf("want 503 with Retry-After, got %d", res.StatusCode)
	}
}

func TestPgInsertDecisionsRoundTrip(t *testing.T) {
	f := dbFixture(t)
	a, b := f.seed(t), f.seed(t)
	ctx := context.Background()

	ev := good()
	ev.AgentID = "agent-pg"
	other := good()
	other.AgentID = "agent-2"
	err := f.store.InsertDecisions(ctx, Principal{TenantID: a.tenant, EnvironmentID: a.id}, []DecisionEvent{ev, other}, time.Now())
	if err != nil {
		t.Fatal(err)
	}

	read := func(e env) (n int) {
		f.inTenant(t, e.tenant, func(tx pgx.Tx) {
			must(t, tx.QueryRow(ctx, "SELECT count(*) FROM decisions WHERE environment_id = $1", e.id).Scan(&n))
		})
		return
	}
	if n := read(a); n != 2 {
		t.Fatalf("env a: %d rows", n)
	}
	if n := read(b); n != 0 {
		t.Fatalf("env b must see none of a's decisions, saw %d", n)
	}

	// The relay can add rows but not read or change them.
	for _, q := range []string{"SELECT count(*) FROM decisions", "UPDATE decisions SET outcome = 'allow'", "DELETE FROM decisions"} {
		if _, err := f.store.pool.Exec(ctx, q); err == nil {
			t.Errorf("%q must be refused to the relay role", q)
		}
	}
	// One bad row fails the whole batch.
	bad := good()
	bad.Outcome = "nope"
	if err := f.store.InsertDecisions(ctx, Principal{TenantID: a.tenant, EnvironmentID: a.id}, []DecisionEvent{ev, bad}, time.Now()); err == nil {
		t.Fatal("a row the database refuses must fail the batch")
	}
	if n := read(a); n != 2 {
		t.Fatalf("a failed batch must leave nothing behind, have %d rows", n)
	}
	// A key can only write to its own tenant's environments.
	if err := f.store.InsertDecisions(ctx, Principal{TenantID: b.tenant, EnvironmentID: a.id}, []DecisionEvent{ev}, time.Now()); err == nil {
		t.Fatal("an environment of another tenant must be refused by the foreign key")
	}
	// What the sanitising lets through, the database accepts: a cleaned hostile name is stored.
	nasty := sanitizeDecision(DecisionEvent{AgentID: "a\x00b", Tool: "t\x00", Phase: "request", Rule: "r", Mode: "enforce", Outcome: "deny"})
	if err := f.store.InsertDecisions(ctx, Principal{TenantID: a.tenant, EnvironmentID: a.id}, []DecisionEvent{nasty}, time.Now()); err != nil {
		t.Fatalf("a cleaned event must be storable: %v", err)
	}
}
