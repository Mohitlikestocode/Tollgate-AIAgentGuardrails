package relay

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// These tests need the control plane's schema (apply it by running the policy-api tests first, which
// make test does) and TG_TEST_DATABASE, the same variable the .NET tests use. The relay connects as its own
// login role, tg_relay_test, never as the owner.

// pgURL turns the Npgsql style connection string used by the .NET tests into a Postgres URL.
func pgURL(t *testing.T, npgsql, user, pass string) string {
	t.Helper()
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

type fixture struct {
	admin *pgxpool.Pool
	store *PgStore
}

func dbFixture(t *testing.T) *fixture {
	t.Helper()
	cs := os.Getenv("TG_TEST_DATABASE")
	if cs == "" {
		t.Skip("TG_TEST_DATABASE is not set. make test sets it.")
	}
	ctx := context.Background()
	admin, err := pgxpool.New(ctx, pgURL(t, cs, "", ""))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(admin.Close)
	var have bool
	if err := admin.QueryRow(ctx, "SELECT to_regclass('public.outbox') IS NOT NULL").Scan(&have); err != nil || !have {
		t.Fatalf("the schema is missing. Run the policy-api tests first (make test does): %v", err)
	}
	store, err := NewPgStore(ctx, pgURL(t, cs, "tg_relay_test", "tg_relay_test_pw"), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(store.Close)
	return &fixture{admin: admin, store: store}
}

// inTenant runs work as the owning role with the tenant set, as policy-api does.
func (f *fixture) inTenant(t *testing.T, tenant string, work func(tx pgx.Tx)) {
	t.Helper()
	ctx := context.Background()
	tx, err := f.admin.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, "SELECT set_config('app.tenant_id', $1, true)", tenant); err != nil {
		t.Fatal(err)
	}
	work(tx)
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

type execer interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

func exec(t *testing.T, x execer, sql string, args ...any) {
	t.Helper()
	if _, err := x.Exec(context.Background(), sql, args...); err != nil {
		t.Fatal(err)
	}
}

type env struct{ tenant, id, secret string }

// seed makes a tenant with one environment and one SDK key.
func (f *fixture) seed(t *testing.T) env {
	t.Helper()
	ctx := context.Background()
	var e env
	must(t, f.admin.QueryRow(ctx, "SELECT gen_random_uuid()::text, gen_random_uuid()::text").Scan(&e.tenant, &e.id))
	raw := make([]byte, 32)
	_, _ = rand.Read(raw)
	e.secret = "tg_live_" + base64.RawURLEncoding.EncodeToString(raw)
	sum := sha256.Sum256([]byte(e.secret))
	f.inTenant(t, e.tenant, func(tx pgx.Tx) {
		exec(t, tx, "INSERT INTO tenants (id, name) VALUES ($1, $2)", e.tenant, "t-"+e.tenant[:8])
		exec(t, tx, "INSERT INTO projects (id, tenant_id, name) VALUES ($1, $1, 'p')", e.tenant)
		exec(t, tx, "INSERT INTO environments (id, tenant_id, project_id, name) VALUES ($1, $2, $2, 'prod')", e.id, e.tenant)
		exec(t, tx, "INSERT INTO sdk_keys (id, tenant_id, environment_id, name, prefix, key_hash) VALUES (gen_random_uuid(), $1, $2, 'k', $3, $4)",
			e.tenant, e.id, e.secret[:12], sum[:])
	})
	return e
}

func (f *fixture) addBundle(t *testing.T, e env, version int, body string) {
	t.Helper()
	f.inTenant(t, e.tenant, func(tx pgx.Tx) {
		exec(t, tx, "INSERT INTO bundles (id, tenant_id, environment_id, version, hash, signature, key_id, body) VALUES (gen_random_uuid(), $1, $2, $3, $5, 'sig', 'kid', $4)",
			e.tenant, e.id, version, []byte(body), fmt.Sprintf("h%d", version))
	})
}

func (f *fixture) addEvent(t *testing.T, e env, topic string, version int) {
	t.Helper()
	f.inTenant(t, e.tenant, func(tx pgx.Tx) {
		exec(t, tx, "INSERT INTO outbox (tenant_id, topic, payload) VALUES ($1, $2, jsonb_build_object('environmentId', $3::text, 'version', $4::int))",
			e.tenant, topic, e.id, version)
	})
}

func TestAuthenticateByHash(t *testing.T) {
	f := dbFixture(t)
	e := f.seed(t)
	ctx := context.Background()

	p, err := f.store.Authenticate(ctx, e.secret)
	if err != nil || p.EnvironmentID != e.id || p.TenantID != e.tenant {
		t.Fatalf("want the seeded environment, got %+v %v", p, err)
	}
	if _, err := f.store.Authenticate(ctx, "tg_live_unknown"); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("an unknown key must be unauthorized, got %v", err)
	}

	exec(t, f.admin, "SELECT 1")
	f.inTenant(t, e.tenant, func(tx pgx.Tx) {
		exec(t, tx, "UPDATE sdk_keys SET revoked_at = now() WHERE environment_id = $1", e.id)
	})
	if _, err := f.store.Authenticate(ctx, e.secret); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("a revoked key must be unauthorized, got %v", err)
	}
}

func TestLoadAllReturnsTheNewestBundlePerEnvironment(t *testing.T) {
	f := dbFixture(t)
	a, b := f.seed(t), f.seed(t)
	f.addBundle(t, a, 1, "a1")
	f.addBundle(t, a, 2, "a2")
	f.addBundle(t, b, 1, "b1")
	empty := f.seed(t) // no bundle yet

	ups, err := f.store.LoadAll(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]EnvUpdate{}
	for _, u := range ups {
		got[u.EnvironmentID] = u
	}
	if u := got[a.id]; u.Version != 2 || string(u.Bundle) != "a2" || u.KeyID != "kid" || u.Hash != "h2" {
		t.Fatalf("env a: %+v", u)
	}
	if u := got[b.id]; u.Version != 1 || string(u.Bundle) != "b1" {
		t.Fatalf("env b must get its own bundle, got %+v", u)
	}
	if _, ok := got[empty.id]; ok {
		t.Fatal("an environment with no bundle must not appear")
	}
}

func TestDrainReturnsEventsOnceAndMarksThemPublished(t *testing.T) {
	f := dbFixture(t)
	e := f.seed(t)
	ctx := context.Background()
	f.addBundle(t, e, 1, "one")
	f.addEvent(t, e, "bundle.published", 1)
	f.addEvent(t, e, "policy.version.created", 7) // not the relay's business: it must stay unpublished

	var mine []EnvUpdate
	// Other tests share the database and may have left many events waiting, so drain until ours arrives.
	for i := 0; i < 1000 && len(mine) == 0; i++ {
		ups, _, err := f.store.Drain(ctx)
		if err != nil {
			t.Fatal(err)
		}
		for _, u := range ups {
			if u.EnvironmentID == e.id {
				mine = append(mine, u)
			}
		}
	}
	if len(mine) != 1 || mine[0].Version != 1 || string(mine[0].Bundle) != "one" {
		t.Fatalf("want exactly the one bundle, got %+v", mine)
	}

	var published, other int
	f.inTenant(t, e.tenant, func(tx pgx.Tx) {
		must(t, tx.QueryRow(ctx, "SELECT count(*) FROM outbox WHERE topic = 'bundle.published' AND published_at IS NOT NULL").Scan(&published))
		must(t, tx.QueryRow(ctx, "SELECT count(*) FROM outbox WHERE topic = 'policy.version.created' AND published_at IS NULL").Scan(&other))
	})
	if published != 1 || other != 1 {
		t.Fatalf("the bundle event must be marked and the other left alone, got %d and %d", published, other)
	}
	for i := 0; i < 5; i++ { // nothing of ours is left, so it can never come back
		ups, _, _ := f.store.Drain(ctx)
		for _, u := range ups {
			if u.EnvironmentID == e.id {
				t.Fatal("an event must be delivered only once")
			}
		}
	}
}

func TestDrainSkipsEventsAnotherReaderHolds(t *testing.T) {
	f := dbFixture(t)
	e := f.seed(t)
	ctx := context.Background()
	f.addBundle(t, e, 1, "one")
	f.addEvent(t, e, "bundle.published", 1)

	// A second reader locks the event. Drain must skip it, not wait for it.
	tx, err := f.store.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	var id int64
	must(t, tx.QueryRow(ctx, "SELECT id FROM outbox WHERE published_at IS NULL AND tenant_id = $1 FOR UPDATE", e.tenant).Scan(&id))

	done := make(chan []EnvUpdate, 1)
	go func() {
		ups, _, _ := f.store.Drain(ctx)
		done <- ups
	}()
	select {
	case ups := <-done:
		for _, u := range ups {
			if u.EnvironmentID == e.id {
				t.Fatal("an event locked by another reader must be skipped")
			}
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Drain waited for a locked event instead of skipping it")
	}
}

func TestChangesSignalsOnANewEvent(t *testing.T) {
	f := dbFixture(t)
	e := f.seed(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ch := f.store.Changes(ctx)

	drainSignals := func(d time.Duration) {
		deadline := time.After(d)
		for {
			select {
			case <-ch:
			case <-deadline:
				return
			}
		}
	}
	drainSignals(500 * time.Millisecond) // the signal sent right after connecting

	f.addBundle(t, e, 1, "x")
	f.addEvent(t, e, "bundle.published", 1)
	select {
	case <-ch:
	case <-time.After(5 * time.Second):
		t.Fatal("no signal after a new event")
	}
}

func TestRelayCannotReadWhatItShouldNot(t *testing.T) {
	f := dbFixture(t)
	for _, q := range []string{"SELECT count(*) FROM guardrails", "SELECT count(*) FROM audit_log", "UPDATE outbox SET payload = '{}'"} {
		if _, err := f.store.pool.Exec(context.Background(), q); err == nil {
			t.Errorf("%q must be refused to the relay role", q)
		}
	}
}
