package relay

import (
	"context"
	"crypto/sha256"
	"errors"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// DrainBatch is how many events one Drain call handles.
const DrainBatch = 100

// PgStore reads from the control plane's Postgres as the tg_relay role (ADR 0011).
// That role can read keys, bundles and events, and mark an event published once. Nothing else.
//
// Lite mode runs one relay: marking an event published tells the others it is handled, so a
// second relay would miss it. The periodic reload covers that, and Scale mode gives each relay
// its own Kafka consumer (ADR 0004).
type PgStore struct {
	pool *pgxpool.Pool
	dsn  string
	log  *slog.Logger
}

// NewPgStore connects. dsn must log in as a member of tg_relay.
func NewPgStore(ctx context.Context, dsn string, log *slog.Logger) (*PgStore, error) {
	if log == nil {
		log = slog.Default()
	}
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		return nil, err
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, err
	}
	return &PgStore{pool: pool, dsn: dsn, log: log}, nil
}

// Close releases the connections.
func (s *PgStore) Close() { s.pool.Close() }

// Authenticate finds a live key by the SHA-256 of its secret. The lookup is by hash, so the secret
// itself is never sent to the database.
func (s *PgStore) Authenticate(ctx context.Context, secret string) (Principal, error) {
	sum := sha256.Sum256([]byte(secret))
	var p Principal
	err := s.pool.QueryRow(ctx,
		"SELECT id::text, tenant_id::text, environment_id::text FROM sdk_keys WHERE key_hash = $1 AND revoked_at IS NULL",
		sum[:]).Scan(&p.KeyID, &p.TenantID, &p.EnvironmentID)
	if errors.Is(err, pgx.ErrNoRows) {
		return Principal{}, ErrUnauthorized
	}
	return p, err
}

// LoadAll returns the newest bundle of every environment that has one.
func (s *PgStore) LoadAll(ctx context.Context) ([]EnvUpdate, error) {
	rows, err := s.pool.Query(ctx, "SELECT id::text, tenant_id::text FROM environments")
	if err != nil {
		return nil, err
	}
	type env struct{ id, tenant string }
	envs, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (env, error) {
		var e env
		return e, r.Scan(&e.id, &e.tenant)
	})
	if err != nil {
		return nil, err
	}

	var out []EnvUpdate
	for _, e := range envs {
		u, ok, err := s.latest(ctx, e.tenant, e.id)
		if err != nil {
			return nil, err
		}
		if ok {
			out = append(out, EnvUpdate{EnvironmentID: e.id, Update: u})
		}
	}
	return out, nil
}

// latest reads one environment's newest bundle. Bundles are tenant scoped, so the tenant is set first.
func (s *PgStore) latest(ctx context.Context, tenant, env string) (Update, bool, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return Update{}, false, err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, "SELECT set_config('app.tenant_id', $1, true)", tenant); err != nil {
		return Update{}, false, err
	}
	var u Update
	var version int64
	err = tx.QueryRow(ctx,
		"SELECT version, key_id, hash, signature, body FROM bundles WHERE environment_id = $1 ORDER BY version DESC LIMIT 1", env,
	).Scan(&version, &u.KeyID, &u.Hash, &u.Signature, &u.Bundle)
	if errors.Is(err, pgx.ErrNoRows) {
		return Update{}, false, nil
	}
	if err != nil {
		return Update{}, false, err
	}
	u.Version = uint64(version)
	return u, true, nil
}

// Drain reads announced bundles, newest events last, and marks those events handled. Rows are locked
// with SKIP LOCKED so two readers never take the same event. LISTEN only says "look now": ids can
// commit out of order, so the table is the truth and this scans it by published_at, not by id.
func (s *PgStore) Drain(ctx context.Context) ([]EnvUpdate, bool, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, false, err
	}
	defer tx.Rollback(ctx)

	rows, err := tx.Query(ctx,
		"SELECT id, tenant_id::text, payload->>'environmentId', (payload->>'version')::bigint FROM outbox "+
			"WHERE published_at IS NULL AND topic = 'bundle.published' ORDER BY id LIMIT $1 FOR UPDATE SKIP LOCKED", DrainBatch)
	if err != nil {
		return nil, false, err
	}
	type event struct {
		id      int64
		tenant  string
		env     string
		version int64
	}
	events, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (event, error) {
		var e event
		return e, r.Scan(&e.id, &e.tenant, &e.env, &e.version)
	})
	if err != nil {
		return nil, false, err
	}
	if len(events) == 0 {
		return nil, false, nil
	}

	var out []EnvUpdate
	ids := make([]int64, 0, len(events))
	for _, e := range events {
		ids = append(ids, e.id)
		if _, err := tx.Exec(ctx, "SELECT set_config('app.tenant_id', $1, true)", e.tenant); err != nil {
			return nil, false, err
		}
		var u Update
		var version int64
		err := tx.QueryRow(ctx,
			"SELECT version, key_id, hash, signature, body FROM bundles WHERE environment_id = $1 AND version = $2", e.env, e.version,
		).Scan(&version, &u.KeyID, &u.Hash, &u.Signature, &u.Bundle)
		if errors.Is(err, pgx.ErrNoRows) {
			// The bundle is written in the same transaction as its event, so this should not happen.
			// The periodic reload picks the bundle up if it ever does.
			s.log.Error("event names a bundle that is missing", "environment", e.env, "version", e.version)
			continue
		}
		if err != nil {
			return nil, false, err
		}
		u.Version = uint64(version)
		out = append(out, EnvUpdate{EnvironmentID: e.env, Update: u})
	}
	if _, err := tx.Exec(ctx, "UPDATE outbox SET published_at = now() WHERE id = ANY($1)", ids); err != nil {
		return nil, false, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, false, err
	}
	return out, len(events) == DrainBatch, nil
}

// InsertDecisions stores a batch for the environment the key belongs to. Tenant and environment come from the
// key, never from the request. COPY does not work with row-level security, so this uses a batch of inserts.
func (s *PgStore) InsertDecisions(ctx context.Context, p Principal, events []DecisionEvent, now time.Time) error {
	batch := &pgx.Batch{}
	for _, e := range events {
		batch.Queue(
			"INSERT INTO decisions (time, tenant_id, environment_id, agent_id, tool, phase, rule, version, mode, outcome, reason, latency_us, trace_id) "+
				"VALUES ($1, $2::uuid, $3::uuid, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13)",
			now, p.TenantID, p.EnvironmentID, e.AgentID, e.Tool, e.Phase, e.Rule, e.Version, e.Mode, e.Outcome, e.Reason, e.LatencyUS, e.TraceID)
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	br := tx.SendBatch(ctx, batch)
	for range events {
		if _, err := br.Exec(); err != nil {
			br.Close()
			return err
		}
	}
	if err := br.Close(); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// Changes listens for new events. It reconnects with a growing, jittered pause, and signals
// after every reconnect so Sync catches up on anything it missed while the link was down.
func (s *PgStore) Changes(ctx context.Context) <-chan struct{} {
	ch := make(chan struct{}, 1)
	signal := func() {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
	go func() {
		wait := time.Second
		for ctx.Err() == nil {
			err := s.listen(ctx, signal)
			if ctx.Err() != nil {
				return
			}
			s.log.Error("listening for changes failed, will retry", "err", err, "in", wait)
			select {
			case <-ctx.Done():
				return
			case <-time.After(jitter(wait)):
			}
			if wait < 30*time.Second {
				wait *= 2
			}
			signal()
		}
	}()
	return ch
}

func (s *PgStore) listen(ctx context.Context, signal func()) error {
	conn, err := pgx.Connect(ctx, s.dsn)
	if err != nil {
		return err
	}
	defer conn.Close(context.Background())
	if _, err := conn.Exec(ctx, "LISTEN tollgate_outbox"); err != nil {
		return err
	}
	signal() // look once right after connecting, in case something arrived before we listened
	for {
		if _, err := conn.WaitForNotification(ctx); err != nil {
			return err
		}
		signal()
	}
}

// jitter returns a random duration between half of d and d, so many relays do not retry together.
func jitter(d time.Duration) time.Duration {
	n := time.Now().UnixNano()
	return d/2 + time.Duration(n%int64(d/2+1))
}

// InsertRecords stores decisions that already carry their tenant, environment and time. The decision sink uses it in
// Scale mode, when the relay put the decisions on a queue first.
func (s *PgStore) InsertRecords(ctx context.Context, recs []DecisionRecord) error {
	batch := &pgx.Batch{}
	for _, r := range recs {
		e := r.DecisionEvent
		batch.Queue(
			"INSERT INTO decisions (time, tenant_id, environment_id, agent_id, tool, phase, rule, version, mode, outcome, reason, latency_us, trace_id) "+
				"VALUES ($1, $2::uuid, $3::uuid, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13)",
			r.Time, r.TenantID, r.EnvironmentID, e.AgentID, e.Tool, e.Phase, e.Rule, e.Version, e.Mode, e.Outcome, e.Reason, e.LatencyUS, e.TraceID)
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	br := tx.SendBatch(ctx, batch)
	for range recs {
		if _, err := br.Exec(); err != nil {
			br.Close()
			return err
		}
	}
	if err := br.Close(); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
