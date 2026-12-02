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

func postDecisions(t *testing.T, srv *httptest.Server, key string, body any) *http.Response {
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
	return res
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
	res := postDecisions(t, srv, goodKey, map[string]any{"decisions": []DecisionEvent{good(), good()}})
	if res.StatusCode != 202 {
		t.Fatalf("want 202, got %d", res.StatusCode)
	}
	if len(sink.got) != 2 || sink.p.EnvironmentID != "env1" || sink.p.TenantID != "t1" {
		t.Fatalf("decisions must be stored for the key's own tenant and environment: %+v %+v", sink.p, sink.got)
	}
}

func TestDecisionsNeedAKeyAndASink(t *testing.T) {
	srv, _ := withSink(t)
	if res := postDecisions(t, srv, "", map[string]any{"decisions": []DecisionEvent{good()}}); res.StatusCode != 401 {
		t.Fatalf("no key: %d", res.StatusCode)
	}
	plain := httptest.NewServer(NewServer(&fakeStore{}, NewHub(0), Config{}).Handler())
	defer plain.Close()
	if res := postDecisions(t, plain, goodKey, map[string]any{"decisions": []DecisionEvent{good()}}); res.StatusCode != 501 {
		t.Fatalf("no sink: %d", res.StatusCode)
	}
}

func TestBadDecisionsAreRefusedWholeAndNothingIsStored(t *testing.T) {
	srv, sink := withSink(t)
	mut := func(f func(*DecisionEvent)) DecisionEvent { e := good(); f(&e); return e }
	bad := map[string]any{
		"empty batch":    map[string]any{"decisions": []DecisionEvent{}},
		"not an object":  `[1,2]`,
		"not json":       `{nope`,
		"unknown field":  `{"decisions":[],"tenantId":"someone-else"}`,
		"too many":       map[string]any{"decisions": make([]DecisionEvent, MaxDecisionBatch+1)},
		"no agent":       map[string]any{"decisions": []DecisionEvent{good(), mut(func(e *DecisionEvent) { e.AgentID = "" })}},
		"agent too long": map[string]any{"decisions": []DecisionEvent{mut(func(e *DecisionEvent) { e.AgentID = strings.Repeat("a", 201) })}},
		"bad phase":      map[string]any{"decisions": []DecisionEvent{mut(func(e *DecisionEvent) { e.Phase = "during" })}},
		"bad mode":       map[string]any{"decisions": []DecisionEvent{mut(func(e *DecisionEvent) { e.Mode = "maybe" })}},
		"bad outcome":    map[string]any{"decisions": []DecisionEvent{mut(func(e *DecisionEvent) { e.Outcome = "block" })}},
		"negative time":  map[string]any{"decisions": []DecisionEvent{mut(func(e *DecisionEvent) { e.LatencyUS = -1 })}},
		"negative ver":   map[string]any{"decisions": []DecisionEvent{mut(func(e *DecisionEvent) { e.Version = -1 })}},
		"long reason":    map[string]any{"decisions": []DecisionEvent{mut(func(e *DecisionEvent) { e.Reason = strings.Repeat("r", 101) })}},
		"long trace":     map[string]any{"decisions": []DecisionEvent{mut(func(e *DecisionEvent) { e.TraceID = strings.Repeat("t", 65) })}},
	}
	for name, body := range bad {
		if res := postDecisions(t, srv, goodKey, body); res.StatusCode != 400 {
			t.Errorf("%s: want 400, got %d", name, res.StatusCode)
		}
	}
	if len(sink.got) != 0 {
		t.Fatalf("a refused batch must store nothing, stored %d", len(sink.got))
	}
	big := `{"decisions":[{"agentId":"` + strings.Repeat("a", 2<<20) + `"}]}`
	if res := postDecisions(t, srv, goodKey, big); res.StatusCode != 413 {
		t.Errorf("a huge body must be 413, got %d", res.StatusCode)
	}
}

func TestAStorageFailureIsRetryable(t *testing.T) {
	srv, sink := withSink(t)
	sink.fail = true
	res := postDecisions(t, srv, goodKey, map[string]any{"decisions": []DecisionEvent{good()}})
	if res.StatusCode != 503 || res.Header.Get("Retry-After") == "" {
		t.Fatalf("want 503 with Retry-After, got %d", res.StatusCode)
	}
}

func TestEventTimeUsesTheSendersClockOnlyWhenBelievable(t *testing.T) {
	now := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	at := func(d time.Duration) *time.Time { x := now.Add(d); return &x }
	if got := eventTime(DecisionEvent{}, now); !got.Equal(now) {
		t.Fatal("no time: use ours")
	}
	if got := eventTime(DecisionEvent{Time: at(-time.Hour)}, now); !got.Equal(now.Add(-time.Hour)) {
		t.Fatal("an event from an hour ago keeps its time")
	}
	if got := eventTime(DecisionEvent{Time: at(-48 * time.Hour)}, now); !got.Equal(now) {
		t.Fatal("two days old: use ours")
	}
	if got := eventTime(DecisionEvent{Time: at(time.Hour)}, now); !got.Equal(now) {
		t.Fatal("from the future: use ours")
	}
}

func TestPgInsertDecisionsRoundTrip(t *testing.T) {
	f := dbFixture(t)
	a, b := f.seed(t), f.seed(t)
	ctx := context.Background()

	ev := good()
	ev.AgentID = "agent-pg"
	old := time.Now().Add(-2 * time.Hour)
	older := good()
	older.AgentID, older.Time = "agent-old", &old
	err := f.store.InsertDecisions(ctx, Principal{TenantID: a.tenant, EnvironmentID: a.id}, []DecisionEvent{ev, older}, time.Now())
	if err != nil {
		t.Fatal(err)
	}

	read := func(e env) (n int, oldest *time.Time) {
		f.inTenant(t, e.tenant, func(tx pgx.Tx) {
			must(t, tx.QueryRow(ctx, "SELECT count(*), min(time) FROM decisions WHERE environment_id = $1", e.id).Scan(&n, &oldest))
		})
		return
	}
	if n, oldest := read(a); n != 2 || oldest == nil || time.Since(*oldest) < time.Hour {
		t.Fatalf("env a: %d rows, oldest %v", n, oldest)
	}
	if n, _ := read(b); n != 0 {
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
	if n, _ := read(a); n != 2 {
		t.Fatalf("a failed batch must leave nothing behind, have %d rows", n)
	}
	// A key can only write to its own tenant's environments.
	if err := f.store.InsertDecisions(ctx, Principal{TenantID: b.tenant, EnvironmentID: a.id}, []DecisionEvent{ev}, time.Now()); err == nil {
		t.Fatal("an environment of another tenant must be refused by the foreign key")
	}
}
