package decisionsink

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/tollgate/tollgate/services/relay"
	"github.com/twmb/franz-go/pkg/kgo"
)

func event(outcome string) relay.DecisionEvent {
	return relay.DecisionEvent{AgentID: "agent-1", Tool: "email.send", Phase: "request", Rule: "pii", Version: 2, Mode: "enforce", Outcome: outcome, Reason: "PII_BLOCKED", LatencyUS: 40, TraceID: "tr-1"}
}

func message(t *testing.T, tenant, env string, e relay.DecisionEvent) *kgo.Record {
	t.Helper()
	b, err := json.Marshal(relay.DecisionRecord{TenantID: tenant, EnvironmentID: env, Time: time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC), DecisionEvent: e})
	if err != nil {
		t.Fatal(err)
	}
	return &kgo.Record{Value: b, Partition: 3, Offset: 41}
}

func TestEncodeRecordsStampsTenantEnvironmentAndTime(t *testing.T) {
	now := time.Date(2026, 12, 2, 10, 0, 0, 0, time.FixedZone("x", 3600))
	recs := relay.EncodeRecords(relay.Principal{TenantID: "t-1", EnvironmentID: "e-1"}, []relay.DecisionEvent{event("deny"), event("allow")}, now)
	if len(recs) != 2 || recs[0].TenantID != "t-1" || recs[1].EnvironmentID != "e-1" || !recs[0].Time.Equal(now) || recs[0].Time.Location() != time.UTC {
		t.Fatalf("%+v", recs)
	}
}

func TestDecodeKeepsGoodMessagesAndCountsBadOnes(t *testing.T) {
	good := message(t, "t-1", "e-1", event("deny"))
	noTenant := message(t, "", "e-1", event("deny"))
	badOutcome := event("deny")
	badOutcome.Outcome = "maybe"
	raw := []*kgo.Record{good, {Value: []byte("not json")}, noTenant, message(t, "t-1", "e-1", badOutcome), {Value: []byte(`{}`)}}
	out, skipped := Decode(raw)
	if len(out) != 1 || skipped != 4 {
		t.Fatalf("kept %d skipped %d", len(out), skipped)
	}
	if out[0].Partition != 3 || out[0].Offset != 41 || out[0].Outcome != "deny" {
		t.Fatalf("%+v", out[0])
	}
}

func TestDecodeCleansTextTheSameWayTheRelayDoes(t *testing.T) {
	e := event("deny")
	e.AgentID = "agent\x00-1\n"
	out, skipped := Decode([]*kgo.Record{message(t, "t-1", "e-1", e)})
	if skipped != 0 || len(out) != 1 || strings.ContainsAny(out[0].AgentID, "\x00\n") {
		t.Fatalf("%v %d", out, skipped)
	}
}

func TestRowsAreOneJSONLinePerDecisionWithTheSourcePosition(t *testing.T) {
	out, _ := Decode([]*kgo.Record{message(t, "t-1", "e-1", event("deny")), message(t, "t-1", "e-1", event("allow"))})
	lines := strings.Split(strings.TrimSpace(string(Rows(out))), "\n")
	if len(lines) != 2 {
		t.Fatalf("%q", lines)
	}
	var row map[string]any
	if err := json.Unmarshal([]byte(lines[0]), &row); err != nil {
		t.Fatal(err)
	}
	if row["time"] != "2026-12-02 10:00:00.000" || row["src_partition"].(float64) != 3 || row["src_offset"].(float64) != 41 || row["tenant_id"] != "t-1" {
		t.Fatalf("%v", row)
	}
}

func TestClickHouseWriterPostsRowsAndReportsErrors(t *testing.T) {
	var query, body, user string
	status := 200
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		query, body = r.URL.Query().Get("query"), string(b)
		user, _, _ = r.BasicAuth()
		w.WriteHeader(status)
		io.WriteString(w, "Code: 60. table missing")
	}))
	defer srv.Close()
	w := ClickHouseWriter{URL: srv.URL, Database: "tollgate", User: "tg", Password: "pw"}
	out, _ := Decode([]*kgo.Record{message(t, "t-1", "e-1", event("deny"))})
	if err := w.Write(context.Background(), out); err != nil {
		t.Fatal(err)
	}
	if query != "INSERT INTO tollgate.decisions FORMAT JSONEachRow" || !strings.Contains(body, `"outcome":"deny"`) || user != "tg" {
		t.Fatalf("%q %q %q", query, body, user)
	}
	status = 500
	if err := w.Write(context.Background(), out); err == nil || !strings.Contains(err.Error(), "table missing") {
		t.Fatalf("a failed insert must be an error with the reason: %v", err)
	}
	status = 200
	if err := w.EnsureSchema(context.Background()); err != nil || !strings.Contains(query, "ReplacingMergeTree") && !strings.Contains(body, "ReplacingMergeTree") {
		t.Fatalf("%v %q", err, query)
	}
}

// A writer that fails twice, to show the sink never drops a batch it could not store.
type flaky struct {
	fails int
	got   [][]Record
}

func (f *flaky) Name() string { return "flaky" }
func (f *flaky) Write(_ context.Context, b []Record) error {
	if f.fails > 0 {
		f.fails--
		return io.ErrUnexpectedEOF
	}
	f.got = append(f.got, b)
	return nil
}

func TestWriteAllRetriesUntilTheWriterSucceeds(t *testing.T) {
	f := &flaky{fails: 2}
	s := &Sink{cfg: Config{Retry: time.Millisecond, Logger: discard()}, writers: []Writer{f}}
	out, _ := Decode([]*kgo.Record{message(t, "t-1", "e-1", event("deny"))})
	if err := s.writeAll(context.Background(), out); err != nil {
		t.Fatal(err)
	}
	if len(f.got) != 1 || s.Snapshot().Failures != 2 {
		t.Fatalf("%d batches, %d failures", len(f.got), s.Snapshot().Failures)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	g := &flaky{fails: 100}
	s2 := &Sink{cfg: Config{Retry: time.Millisecond, Logger: discard()}, writers: []Writer{g}}
	if err := s2.writeAll(ctx, out); err == nil {
		t.Fatal("a cancelled context must stop the retries")
	}
}

func discard() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }
