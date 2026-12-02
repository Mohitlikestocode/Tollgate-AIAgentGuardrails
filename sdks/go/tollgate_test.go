package tollgate

import (
	"context"
	"crypto/ecdsa"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tollgate/tollgate/services/compiler"
	"github.com/tollgate/tollgate/services/evaluator"
	"github.com/tollgate/tollgate/services/relay"
)

const (
	sdkKey = "tg_live_abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNO12"
	tenant = "tenant-1"
	envID  = "env-1"
)

type keyStore struct{}

func (keyStore) Authenticate(_ context.Context, s string) (relay.Principal, error) {
	if s != sdkKey {
		return relay.Principal{}, relay.ErrUnauthorized
	}
	return relay.Principal{TenantID: tenant, EnvironmentID: envID}, nil
}

// world is a real relay in front of a hub the test controls, plus the keys that sign bundles.
type world struct {
	t       *testing.T
	key     *ecdsa.PrivateKey
	pubPEM  []byte
	hub     *relay.Hub
	srv     *httptest.Server
	down    atomic.Bool
	mu      sync.Mutex
	lastIDs []string
}

func newWorld(t *testing.T) *world {
	t.Helper()
	k, _ := compiler.GenerateKey()
	pem, _ := compiler.EncodePublicKey(&k.PublicKey)
	w := &world{t: t, key: k, pubPEM: pem, hub: relay.NewHub(0)}
	inner := relay.NewServer(keyStore{}, w.hub, relay.Config{PingEvery: 40 * time.Millisecond}).Handler()
	w.srv = httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		w.mu.Lock()
		w.lastIDs = append(w.lastIDs, r.Header.Get("Last-Event-ID"))
		w.mu.Unlock()
		if w.down.Load() {
			rw.Header().Set("Retry-After", "1")
			http.Error(rw, "down", http.StatusServiceUnavailable)
			return
		}
		inner.ServeHTTP(rw, r)
	}))
	t.Cleanup(w.srv.Close)
	return w
}

func spec() compiler.Spec {
	return compiler.Spec{Type: compiler.TypeFlag, FailureMode: compiler.FailOpen}
}

// bundle builds and signs a bundle. tweak lets a test break it on purpose.
func (w *world) bundle(version uint64, tweak func(*compiler.Bundle)) *compiler.Signed {
	b := compiler.Bundle{
		Tenant: tenant, Environment: envID, KeyID: compiler.KeyID(&w.key.PublicKey), Version: version,
		Items: []compiler.Item{{Key: "rule-a", Baseline: &compiler.VersionRef{Version: 1, Spec: spec()}, Mode: compiler.ModeEnforce}},
	}
	if tweak != nil {
		tweak(&b)
	}
	s, err := compiler.Build(b, w.key)
	if err != nil {
		w.t.Fatal(err)
	}
	return s
}

func (w *world) publish(s *compiler.Signed, version uint64) {
	w.hub.Set(envID, relay.Update{Version: version, KeyID: compiler.KeyID(&w.key.PublicKey), Hash: s.Hash, Signature: s.Signature, Bundle: s.Bundle})
}

func (w *world) client(opts func(*Options)) *Client {
	o := Options{
		RelayURL: w.srv.URL, SDKKey: sdkKey, PublicKeyPEM: w.pubPEM, TenantID: tenant, EnvironmentID: envID,
		Logger:      slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelError})),
		BackoffBase: 10 * time.Millisecond, BackoffMax: 50 * time.Millisecond, IdleTimeout: 2 * time.Second,
	}
	if opts != nil {
		opts(&o)
	}
	c, err := New(o)
	if err != nil {
		w.t.Fatal(err)
	}
	return c
}

func start(t *testing.T, c *Client) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { c.Start(ctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
}

func waitVersion(t *testing.T, c *Client, v uint64) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if c.Version() == v {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("client is at v%d, want v%d", c.Version(), v)
}

func TestReceivesVerifiesAndFollowsUpdates(t *testing.T) {
	w := newWorld(t)
	w.publish(w.bundle(1, nil), 1)
	var updates []uint64
	var mu sync.Mutex
	c := w.client(func(o *Options) {
		o.OnUpdate = func(v uint64) { mu.Lock(); updates = append(updates, v); mu.Unlock() }
	})
	if c.Bundle() != nil {
		t.Fatal("before connecting there is no bundle")
	}
	start(t, c)
	waitVersion(t, c, 1)
	w.publish(w.bundle(2, nil), 2)
	waitVersion(t, c, 2)

	mu.Lock()
	defer mu.Unlock()
	if len(updates) != 2 || updates[0] != 1 || updates[1] != 2 {
		t.Fatalf("OnUpdate calls: %v", updates)
	}
	if e, s, ok := c.Resolve("rule-a", "agent-1"); !ok || e == nil || e.Version != 1 || s != nil {
		t.Fatalf("Resolve: %+v %+v %v", e, s, ok)
	}
	if _, _, ok := c.Resolve("nope", "agent-1"); ok {
		t.Fatal("an unknown rule must not resolve")
	}
}

func TestRefusesBundlesThatFailAnyCheckAndKeepsTheLastGoodOne(t *testing.T) {
	w := newWorld(t)
	other, _ := compiler.GenerateKey()
	w.publish(w.bundle(1, nil), 1)
	var rejected atomic.Int32
	c := w.client(func(o *Options) { o.OnReject = func(uint64, error) { rejected.Add(1) } })
	start(t, c)
	waitVersion(t, c, 1)

	bad := map[string]*compiler.Signed{}
	s, _ := compiler.Build(compiler.Bundle{Tenant: tenant, Environment: envID, KeyID: compiler.KeyID(&other.PublicKey), Version: 2}, other)
	bad["signed by an unpinned key"] = s
	bad["other tenant"] = w.bundle(3, func(b *compiler.Bundle) { b.Tenant = "someone-else" })
	bad["other environment"] = w.bundle(4, func(b *compiler.Bundle) { b.Environment = "env-9" })
	bad["names an unpinned key id"] = w.bundle(5, func(b *compiler.Bundle) { b.KeyID = "0000000000000000" })
	tampered := w.bundle(6, nil)
	tampered.Hash = "00" + tampered.Hash[2:]
	bad["tampered hash"] = tampered

	n := uint64(1)
	for name, s := range bad {
		n++
		before := rejected.Load()
		w.publish(s, n) // the relay does not look inside: it forwards whatever the control plane signed
		deadline := time.Now().Add(3 * time.Second)
		for rejected.Load() == before && time.Now().Before(deadline) {
			time.Sleep(5 * time.Millisecond)
		}
		if rejected.Load() == before {
			t.Errorf("%s: was not refused", name)
		}
		if c.Version() != 1 {
			t.Fatalf("%s: the SDK moved to v%d, it must keep v1", name, c.Version())
		}
	}
	if c.Rejected() != int64(len(bad)) {
		t.Errorf("Rejected() = %d, want %d", c.Rejected(), len(bad))
	}
	// A good bundle after all that bad news still works.
	w.publish(w.bundle(50, nil), 50)
	waitVersion(t, c, 50)
}

func TestNeverGoesBackToAnOlderBundle(t *testing.T) {
	w := newWorld(t)
	c := w.client(nil)
	if err := c.install(w.bundle(5, nil), false); err != nil {
		t.Fatal(err)
	}
	for _, v := range []uint64{5, 4, 1} {
		if err := c.install(w.bundle(v, nil), false); err == nil {
			t.Errorf("v%d must be refused when v5 is held", v)
		}
	}
	if c.Version() != 5 {
		t.Fatalf("version is %d", c.Version())
	}
}

func TestDiskCacheLetsARestartWorkWithTheRelayDown(t *testing.T) {
	w := newWorld(t)
	cache := filepath.Join(t.TempDir(), "bundle.json")
	w.publish(w.bundle(3, nil), 3)
	c1 := w.client(func(o *Options) { o.CachePath = cache })
	start(t, c1)
	waitVersion(t, c1, 3)

	// A new process, relay unreachable: it has a bundle before it connects to anything.
	w.down.Store(true)
	w.srv.CloseClientConnections()
	c2 := w.client(func(o *Options) { o.CachePath = cache })
	if c2.Version() != 3 || c2.Bundle() == nil {
		t.Fatalf("expected to start from the cache at v3, got v%d", c2.Version())
	}
	start(t, c2) // keeps trying, harmlessly
	time.Sleep(100 * time.Millisecond)
	if c2.Version() != 3 {
		t.Fatal("an unreachable relay must not take the bundle away")
	}
}

func TestACacheThatIsDamagedForgedOrForAnotherEnvironmentIsIgnored(t *testing.T) {
	w := newWorld(t)
	dir := t.TempDir()
	other, _ := compiler.GenerateKey()
	forged, _ := compiler.Build(compiler.Bundle{Tenant: tenant, Environment: envID, KeyID: compiler.KeyID(&other.PublicKey), Version: 9}, other)
	wrongEnv := w.bundle(9, func(b *compiler.Bundle) { b.Environment = "env-9" })

	cases := map[string][]byte{"garbage": []byte("{{{"), "empty": {}}
	for name, s := range map[string]*compiler.Signed{"forged": forged, "wrong environment": wrongEnv} {
		raw, _ := json.Marshal(s)
		cases[name] = raw
	}
	for name, content := range cases {
		path := filepath.Join(dir, name+".json")
		if err := os.WriteFile(path, content, 0o600); err != nil {
			t.Fatal(err)
		}
		c := w.client(func(o *Options) { o.CachePath = path })
		if c.Bundle() != nil {
			t.Errorf("%s: a bad cache must not be used", name)
		}
	}
	missing := w.client(func(o *Options) { o.CachePath = filepath.Join(dir, "does-not-exist.json") })
	if missing.Bundle() != nil {
		t.Error("a missing cache means no bundle yet")
	}
}

func TestSurvivesAnOutageAndResumesFromWhatItHolds(t *testing.T) {
	w := newWorld(t)
	w.publish(w.bundle(1, nil), 1)
	c := w.client(nil)
	start(t, c)
	waitVersion(t, c, 1)

	w.down.Store(true)
	w.srv.CloseClientConnections()
	w.publish(w.bundle(2, nil), 2) // published while the client cannot hear it
	time.Sleep(150 * time.Millisecond)
	if c.Version() != 1 || c.Bundle() == nil {
		t.Fatal("during the outage the SDK keeps its last good bundle")
	}
	w.down.Store(false)
	waitVersion(t, c, 2)

	w.mu.Lock()
	defer w.mu.Unlock()
	resumed := false
	for _, id := range w.lastIDs {
		if id == strconv.Itoa(1) {
			resumed = true
		}
	}
	if !resumed {
		t.Fatalf("a reconnect must send Last-Event-ID of the held version, saw %q", w.lastIDs)
	}
}

func TestADeadSilentConnectionIsDropped(t *testing.T) {
	var conns atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		conns.Add(1)
		rw.Header().Set("Content-Type", "text/event-stream")
		rw.WriteHeader(200)
		rw.(http.Flusher).Flush()
		<-r.Context().Done() // says nothing, ever: not even a heartbeat
	}))
	defer srv.Close()
	k, _ := compiler.GenerateKey()
	pem, _ := compiler.EncodePublicKey(&k.PublicKey)
	c, err := New(Options{RelayURL: srv.URL, SDKKey: sdkKey, PublicKeyPEM: pem, TenantID: tenant, EnvironmentID: envID,
		IdleTimeout: 80 * time.Millisecond, BackoffBase: time.Millisecond, BackoffMax: 5 * time.Millisecond,
		Logger: slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelError}))})
	if err != nil {
		t.Fatal(err)
	}
	start(t, c)
	deadline := time.Now().Add(3 * time.Second)
	for conns.Load() < 3 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if conns.Load() < 3 {
		t.Fatalf("a silent connection must be dropped and retried, saw %d connections", conns.Load())
	}
}

func TestBadKeyIsRetriedSlowlyNotGivenUpOn(t *testing.T) {
	w := newWorld(t)
	c := w.client(func(o *Options) { o.SDKKey = "tg_live_wrongwrongwrongwrongwrongwrongwrongwrongwro" })
	start(t, c)
	time.Sleep(200 * time.Millisecond)
	if c.Bundle() != nil {
		t.Fatal("a bad key must get nothing")
	}
}

func TestBackoffIsBoundedAndJittered(t *testing.T) {
	base, max := 100*time.Millisecond, 10*time.Second
	seen := map[time.Duration]bool{}
	for n := 0; n < 100; n++ {
		for i := 0; i < 50; i++ {
			d := Backoff(n, base, max)
			if d < 0 || d > max {
				t.Fatalf("Backoff(%d) = %v is outside 0..%v", n, d, max)
			}
			if n == 0 && d > base {
				t.Fatalf("the first wait must be at most base, got %v", d)
			}
			seen[d] = true
		}
	}
	if len(seen) < 100 {
		t.Fatalf("waits are not spread out: only %d distinct values", len(seen))
	}
	// Late attempts must be able to reach near the cap, so the average climbs.
	var sum time.Duration
	for i := 0; i < 2000; i++ {
		sum += Backoff(50, base, max)
	}
	if avg := sum / 2000; avg < max/3 {
		t.Fatalf("average late wait %v is too small for a cap of %v", avg, max)
	}
	if Backoff(-3, base, max) > base {
		t.Fatal("a negative attempt count behaves like the first")
	}
}

func TestRetryAfterIsHonoured(t *testing.T) {
	var times []time.Time
	var mu sync.Mutex
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		mu.Lock()
		times = append(times, time.Now())
		mu.Unlock()
		rw.Header().Set("Retry-After", "1")
		http.Error(rw, "busy", http.StatusServiceUnavailable)
	}))
	defer srv.Close()
	k, _ := compiler.GenerateKey()
	pem, _ := compiler.EncodePublicKey(&k.PublicKey)
	c, _ := New(Options{RelayURL: srv.URL, SDKKey: sdkKey, PublicKeyPEM: pem, TenantID: tenant, EnvironmentID: envID,
		BackoffBase: time.Millisecond, BackoffMax: 2 * time.Millisecond,
		Logger: slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelError}))})
	start(t, c)
	time.Sleep(1300 * time.Millisecond)
	mu.Lock()
	defer mu.Unlock()
	if len(times) != 2 || times[1].Sub(times[0]) < 900*time.Millisecond {
		t.Fatalf("with Retry-After: 1 the second try must wait about a second, got %d tries", len(times))
	}
}

func TestOptionsAreChecked(t *testing.T) {
	k, _ := compiler.GenerateKey()
	pem, _ := compiler.EncodePublicKey(&k.PublicKey)
	good := Options{RelayURL: "http://x", SDKKey: sdkKey, PublicKeyPEM: pem, TenantID: "t", EnvironmentID: "e"}
	if _, err := New(good); err != nil {
		t.Fatal(err)
	}
	for name, mutate := range map[string]func(*Options){
		"no relay":        func(o *Options) { o.RelayURL = "" },
		"not a key":       func(o *Options) { o.SDKKey = "sk_nope" },
		"no tenant":       func(o *Options) { o.TenantID = "" },
		"no environment":  func(o *Options) { o.EnvironmentID = "" },
		"no public key":   func(o *Options) { o.PublicKeyPEM = nil },
		"junk public key": func(o *Options) { o.PublicKeyPEM = []byte("junk") },
	} {
		o := good
		mutate(&o)
		if _, err := New(o); err == nil {
			t.Errorf("%s must be refused", name)
		}
	}
}

func TestCheckUsesTheCurrentBundle(t *testing.T) {
	w := newWorld(t)
	c := w.client(nil)
	call := evaluator.Call{AgentID: "a", Tool: "email.send", Phase: "request", Args: map[string]any{"to": "bob@example.com"}}
	if r := c.Check(call); r.Outcome != evaluator.Allow {
		t.Fatalf("with no bundle nothing is enforced: %+v", r)
	}
	rule := compiler.Spec{Type: compiler.TypeContentRule, Detectors: []string{"email_address"}, Action: "redact",
		AppliesTo: compiler.AppliesTo{Tools: []string{"email.send"}, Phase: "request"}, FailureMode: compiler.FailClosed}
	s := w.bundle(1, func(b *compiler.Bundle) {
		b.Items = []compiler.Item{{Key: "pii", Baseline: &compiler.VersionRef{Version: 1, Spec: rule}, Mode: compiler.ModeEnforce}}
	})
	if err := c.install(s, false); err != nil {
		t.Fatal(err)
	}
	r := c.Check(call)
	if r.Outcome != evaluator.Redact || r.Args["to"] != "[REDACTED:email_address]" {
		t.Fatalf("%+v", r)
	}
}

func TestAFreshClientWithAFloorRefusesAnOlderBundle(t *testing.T) {
	w := newWorld(t)
	c := w.client(func(o *Options) { o.MinVersion = 10 })
	for _, v := range []uint64{1, 5, 9} {
		if err := c.install(w.bundle(v, nil), false); err == nil {
			t.Errorf("v%d is below the floor of 10 and must be refused even though it is validly signed", v)
		}
	}
	if c.Bundle() != nil {
		t.Fatal("nothing below the floor may be installed")
	}
	if err := c.install(w.bundle(10, nil), false); err != nil {
		t.Fatalf("the floor itself is accepted: %v", err)
	}
	if err := c.install(w.bundle(11, nil), false); err != nil {
		t.Fatalf("newer is accepted: %v", err)
	}
}

func TestAResetFromTheRelayIsLoudAndKeepsTheBundle(t *testing.T) {
	w := newWorld(t)
	var rejects atomic.Int32
	c := w.client(func(o *Options) { o.OnReject = func(uint64, error) { rejects.Add(1) } })
	if err := c.install(w.bundle(5, nil), false); err != nil {
		t.Fatal(err)
	}
	c.handle("reset", `{"reason":"behind"}`)
	if rejects.Load() != 1 || c.Rejected() != 1 || c.Version() != 5 {
		t.Fatalf("a reset must be reported and must not change the bundle: rejects %d, rejected %d, v%d", rejects.Load(), c.Rejected(), c.Version())
	}
}

func TestTheSDKNeverFollowsARedirectWithItsKey(t *testing.T) {
	var hits atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) { hits.Add(1) }))
	defer other.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		http.Redirect(rw, r, other.URL, http.StatusTemporaryRedirect)
	}))
	defer srv.Close()
	k, _ := compiler.GenerateKey()
	pem, _ := compiler.EncodePublicKey(&k.PublicKey)
	c, err := New(Options{RelayURL: srv.URL, SDKKey: sdkKey, PublicKeyPEM: pem, TenantID: tenant, EnvironmentID: envID,
		BackoffBase: time.Millisecond, BackoffMax: 2 * time.Millisecond,
		Logger: slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelError}))})
	if err != nil {
		t.Fatal(err)
	}
	start(t, c)
	time.Sleep(150 * time.Millisecond)
	if hits.Load() != 0 {
		t.Fatal("the SDK followed a redirect and would have sent its SDK key to another address")
	}
}
