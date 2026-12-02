package decisionsink

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/tollgate/tollgate/services/relay"
)

// PgWriter writes to the decisions table the canary judge and `tg tail` read.
type PgWriter struct{ Store *relay.PgStore }

// Name implements Writer.
func (PgWriter) Name() string { return "postgres" }

// Write implements Writer.
func (w PgWriter) Write(ctx context.Context, batch []Record) error {
	recs := make([]relay.DecisionRecord, len(batch))
	for i, r := range batch {
		recs[i] = r.DecisionRecord
	}
	return w.Store.InsertRecords(ctx, recs)
}

// ClickHouseSchema creates the long history table. ReplacingMergeTree keeps one row for each queue message, so a batch
// that is read twice does not count twice once the table has merged. Use FINAL, or the dedupe view, for exact counts.
const ClickHouseSchema = `CREATE TABLE IF NOT EXISTS %s.decisions (
  time DateTime64(3, 'UTC'),
  tenant_id UUID,
  environment_id UUID,
  agent_id String,
  tool String,
  phase LowCardinality(String),
  rule String,
  version UInt32,
  mode LowCardinality(String),
  outcome LowCardinality(String),
  reason String,
  latency_us UInt64,
  trace_id String,
  src_partition UInt32,
  src_offset UInt64
) ENGINE = ReplacingMergeTree
PARTITION BY toYYYYMM(time)
ORDER BY (tenant_id, environment_id, src_partition, src_offset)`

// ClickHouseWriter writes over ClickHouse's HTTP interface, so it needs no driver.
type ClickHouseWriter struct {
	URL      string // for example http://clickhouse:8123
	Database string
	User     string
	Password string
	Client   *http.Client
}

// Name implements Writer.
func (ClickHouseWriter) Name() string { return "clickhouse" }

func (w ClickHouseWriter) client() *http.Client {
	if w.Client != nil {
		return w.Client
	}
	return &http.Client{Timeout: 30 * time.Second}
}

func (w ClickHouseWriter) post(ctx context.Context, query string, body io.Reader) error {
	u, err := url.Parse(w.URL)
	if err != nil {
		return err
	}
	q := u.Query()
	q.Set("query", query)
	q.Set("date_time_input_format", "best_effort")
	u.RawQuery = q.Encode()
	req, err := http.NewRequestWithContext(ctx, "POST", u.String(), body)
	if err != nil {
		return err
	}
	if w.User != "" {
		req.SetBasicAuth(w.User, w.Password)
	}
	res, err := w.client().Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode >= 300 {
		msg, _ := io.ReadAll(io.LimitReader(res.Body, 2000))
		return fmt.Errorf("clickhouse answered %d: %s", res.StatusCode, strings.TrimSpace(string(msg)))
	}
	return nil
}

// EnsureSchema creates the database and table if they are not there.
func (w ClickHouseWriter) EnsureSchema(ctx context.Context) error {
	if err := w.post(ctx, "CREATE DATABASE IF NOT EXISTS "+w.Database, nil); err != nil {
		return err
	}
	return w.post(ctx, fmt.Sprintf(ClickHouseSchema, w.Database), nil)
}

type chRow struct {
	Time          string `json:"time"`
	TenantID      string `json:"tenant_id"`
	EnvironmentID string `json:"environment_id"`
	AgentID       string `json:"agent_id"`
	Tool          string `json:"tool"`
	Phase         string `json:"phase"`
	Rule          string `json:"rule"`
	Version       int    `json:"version"`
	Mode          string `json:"mode"`
	Outcome       string `json:"outcome"`
	Reason        string `json:"reason"`
	LatencyUS     int64  `json:"latency_us"`
	TraceID       string `json:"trace_id"`
	SrcPartition  int32  `json:"src_partition"`
	SrcOffset     int64  `json:"src_offset"`
}

// Rows renders a batch as JSONEachRow, one line for each decision.
func Rows(batch []Record) []byte {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	for _, r := range batch {
		e := r.DecisionEvent
		_ = enc.Encode(chRow{
			Time: r.Time.UTC().Format("2006-01-02 15:04:05.000"), TenantID: r.TenantID, EnvironmentID: r.EnvironmentID,
			AgentID: e.AgentID, Tool: e.Tool, Phase: e.Phase, Rule: e.Rule, Version: e.Version, Mode: e.Mode, Outcome: e.Outcome,
			Reason: e.Reason, LatencyUS: e.LatencyUS, TraceID: e.TraceID, SrcPartition: r.Partition, SrcOffset: r.Offset,
		})
	}
	return b.Bytes()
}

// Write implements Writer.
func (w ClickHouseWriter) Write(ctx context.Context, batch []Record) error {
	return w.post(ctx, "INSERT INTO "+w.Database+".decisions FORMAT JSONEachRow", bytes.NewReader(Rows(batch)))
}
