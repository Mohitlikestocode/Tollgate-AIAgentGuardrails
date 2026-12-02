package relay

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const goodKey = "tg_live_abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNO12"

type fakeStore struct {
	calls   atomic.Int32
	revoked atomic.Bool
	fail    atomic.Bool
}

func (f *fakeStore) Authenticate(_ context.Context, secret string) (Principal, error) {
	f.calls.Add(1)
	if f.fail.Load() {
		return Principal{}, io.ErrUnexpectedEOF
	}
	if secret != goodKey || f.revoked.Load() {
		return Principal{}, ErrUnauthorized
	}
	return Principal{TenantID: "t1", EnvironmentID: "env1", KeyID: "k1"}, nil
}

type event struct {
	Name, ID string
	Data     json.RawMessage
}

// events reads SSE events from a response body until it ends.
func events(body io.Reader) <-chan event {
	out := make(chan event, 1024)
	go func() {
		defer close(out)
		sc := bufio.NewScanner(body)
		sc.Buffer(make([]byte, 1<<20), 1<<20)
		var cur event
		for sc.Scan() {
			line := sc.Text()
			switch {
			case line == "":
				if cur.Name != "" {
					out <- cur
				}
				cur = event{}
			case strings.HasPrefix(line, "id: "):
				cur.ID = line[4:]
			case strings.HasPrefix(line, "event: "):
				cur.Name = line[7:]
			case strings.HasPrefix(line, "data: "):
				cur.Data = json.RawMessage(line[6:])
			}
		}
	}()
	return out
}

func next(t *testing.T, ch <-chan event) event {
	t.Helper()
	select {
	case e, ok := <-ch:
		if !ok {
			t.Fatal("stream ended")
		}
		return e
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for an event")
	}
	return event{}
}

func setup(t *testing.T, cfg Config) (*httptest.Server, *Hub, *fakeStore) {
	t.Helper()
	hub := NewHub(0)
	st := &fakeStore{}
	srv := httptest.NewServer(NewServer(st, hub, cfg).Handler())
	t.Cleanup(srv.Close)
	return srv, hub, st
}

func open(t *testing.T, srv *httptest.Server, key, lastID string) (*http.Response, <-chan event) {
	t.Helper()
	req, _ := http.NewRequest("GET", srv.URL+"/v1/stream", nil)
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	if lastID != "" {
		req.Header.Set("Last-Event-ID", lastID)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	res, err := http.DefaultClient.Do(req.WithContext(ctx))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { res.Body.Close() })
	if res.StatusCode != 200 {
		return res, nil
	}
	return res, events(res.Body)
}

func version(t *testing.T, e event) uint64 {
	t.Helper()
	var u Update
	if err := json.Unmarshal(e.Data, &u); err != nil {
		t.Fatal(err)
	}
	return u.Version
}

func TestStreamNeedsAValidKey(t *testing.T) {
	srv, _, st := setup(t, Config{})
	before := st.calls.Load()
	for name, key := range map[string]string{"none": "", "wrong prefix": "sk_live_abc", "unknown": "tg_live_nope", "too long": "tg_live_" + strings.Repeat("a", 300)} {
		res, _ := open(t, srv, key, "")
		if res.StatusCode != 401 {
			t.Errorf("%s: want 401, got %d", name, res.StatusCode)
		}
	}
	// Junk with the wrong shape never reaches the database.
	if got := st.calls.Load() - before; got != 1 {
		t.Errorf("only the well-formed unknown key should reach the store, got %d lookups", got)
	}
}

func TestStoreOutageIs503NotAnAuthFailure(t *testing.T) {
	srv, _, st := setup(t, Config{})
	st.fail.Store(true)
	res, _ := open(t, srv, goodKey, "")
	if res.StatusCode != 503 || res.Header.Get("Retry-After") == "" {
		t.Fatalf("want 503 with Retry-After, got %d", res.StatusCode)
	}
}

func TestNewClientGetsTheNewestSnapshotThenPushes(t *testing.T) {
	srv, hub, _ := setup(t, Config{})
	hub.Set("env1", up(3))
	_, ch := open(t, srv, goodKey, "")

	first := next(t, ch)
	if first.Name != "snapshot" || first.ID != "3" || version(t, first) != 3 {
		t.Fatalf("want snapshot v3, got %+v", first)
	}
	hub.Set("env1", up(4))
	if e := next(t, ch); e.Name != "snapshot" || version(t, e) != 4 {
		t.Fatalf("want pushed snapshot v4, got %+v", e)
	}
	// Another environment's bundle must never reach this client.
	hub.Set("env2", up(9))
	hub.Set("env1", up(5))
	if e := next(t, ch); version(t, e) != 5 {
		t.Fatalf("want v5, got %+v", e)
	}
}

func TestResumeOnlySendsWhatTheClientLacks(t *testing.T) {
	srv, hub, _ := setup(t, Config{PingEvery: 50 * time.Millisecond})
	hub.Set("env1", up(7))

	_, ch := open(t, srv, goodKey, "7") // already up to date
	if e := next(t, ch); e.Name != "ping" {
		t.Fatalf("an up to date client gets no snapshot, only pings; got %+v", e)
	}
	_, ch2 := open(t, srv, goodKey, "5") // behind
	if e := next(t, ch2); e.Name != "snapshot" || version(t, e) != 7 {
		t.Fatalf("want the newest snapshot, got %+v", e)
	}
	_, ch3 := open(t, srv, goodKey, "99") // ahead of the relay
	if e := next(t, ch3); e.Name != "reset" {
		t.Fatalf("a client ahead of the relay must be told to reset, got %+v", e)
	}
	res, _ := open(t, srv, goodKey, "abc")
	if res.StatusCode != 400 {
		t.Fatalf("a bad Last-Event-ID must be 400, got %d", res.StatusCode)
	}
}

func TestSlowClientSkipsToTheNewest(t *testing.T) {
	srv, hub, _ := setup(t, Config{})
	hub.Set("env1", up(1))
	_, ch := open(t, srv, goodKey, "")
	if version(t, next(t, ch)) != 1 {
		t.Fatal("want v1 first")
	}
	// A burst of updates. The client must end up at the newest, and it must not be sent every one of them.
	for v := uint64(2); v <= 200; v++ {
		hub.Set("env1", up(v))
	}
	var last uint64
	seen := 0
	deadline := time.After(3 * time.Second)
	for last < 200 {
		select {
		case e := <-ch:
			last = version(t, e)
			seen++
		case <-deadline:
			t.Fatalf("never reached v200, last was %d", last)
		}
	}
	if seen >= 199 {
		t.Fatalf("a client that fell behind should skip versions, but saw %d of 199", seen)
	}
}

func TestHeartbeat(t *testing.T) {
	srv, _, _ := setup(t, Config{PingEvery: 30 * time.Millisecond})
	_, ch := open(t, srv, goodKey, "")
	for i := 0; i < 2; i++ {
		if e := next(t, ch); e.Name != "ping" {
			t.Fatalf("want ping, got %+v", e)
		}
	}
}

func TestDisconnectFreesTheSlot(t *testing.T) {
	srv, hub, _ := setup(t, Config{PingEvery: 20 * time.Millisecond})
	ctx, cancel := context.WithCancel(context.Background())
	req, _ := http.NewRequestWithContext(ctx, "GET", srv.URL+"/v1/stream", nil)
	req.Header.Set("Authorization", "Bearer "+goodKey)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	ch := events(res.Body)
	next(t, ch)
	if c, _ := hub.Stats(); c != 1 {
		t.Fatalf("want 1 connection, got %d", c)
	}
	cancel()
	res.Body.Close()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if c, _ := hub.Stats(); c == 0 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("the connection slot was not freed after the client left")
}

func TestFullRelayAsksClientsToRetryLater(t *testing.T) {
	hub := NewHub(1)
	st := &fakeStore{}
	srv := httptest.NewServer(NewServer(st, hub, Config{}).Handler())
	t.Cleanup(srv.Close) // registered first, so it runs after the client connection is closed
	_, ch := open(t, srv, goodKey, "")
	_ = ch
	deadline := time.Now().Add(2 * time.Second)
	for {
		if c, _ := hub.Stats(); c == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("first client never registered")
		}
		time.Sleep(5 * time.Millisecond)
	}
	res, _ := open(t, srv, goodKey, "")
	if res.StatusCode != 503 || res.Header.Get("Retry-After") == "" {
		t.Fatalf("want 503 with Retry-After, got %d", res.StatusCode)
	}
}

func TestKeyLookupsAreCachedBriefly(t *testing.T) {
	srv, hub, st := setup(t, Config{AuthCacheTTL: 100 * time.Millisecond})
	hub.Set("env1", up(1))
	get := func() int {
		req, _ := http.NewRequest("GET", srv.URL+"/v1/bundle", nil)
		req.Header.Set("Authorization", "Bearer "+goodKey)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		return res.StatusCode
	}
	for i := 0; i < 5; i++ {
		if get() != 200 {
			t.Fatal("want 200")
		}
	}
	if st.calls.Load() != 1 {
		t.Fatalf("five requests should cost one lookup, got %d", st.calls.Load())
	}
	st.revoked.Store(true)
	if get() != 200 {
		t.Fatal("a revoked key keeps working until the cache entry expires")
	}
	time.Sleep(150 * time.Millisecond)
	if get() != 401 {
		t.Fatal("after the cache expires the revoked key must be refused")
	}
}

func TestPollingEndpointWithETag(t *testing.T) {
	srv, hub, _ := setup(t, Config{})
	do := func(inm string) *http.Response {
		req, _ := http.NewRequest("GET", srv.URL+"/v1/bundle", nil)
		req.Header.Set("Authorization", "Bearer "+goodKey)
		if inm != "" {
			req.Header.Set("If-None-Match", inm)
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { res.Body.Close() })
		return res
	}
	if do("").StatusCode != 404 {
		t.Fatal("nothing published yet must be 404")
	}
	hub.Set("env1", up(4))
	res := do("")
	if res.StatusCode != 200 || res.Header.Get("ETag") != `"4"` {
		t.Fatalf("want 200 with ETag 4, got %d %q", res.StatusCode, res.Header.Get("ETag"))
	}
	var u Update
	_ = json.NewDecoder(res.Body).Decode(&u)
	if u.Version != 4 || string(u.Bundle) != "b" {
		t.Fatalf("unexpected body %+v", u)
	}
	if do(`"4"`).StatusCode != 304 {
		t.Fatal("an unchanged version must be 304")
	}
	hub.Set("env1", up(5))
	if do(`"4"`).StatusCode != 200 {
		t.Fatal("a newer version must be 200")
	}
}

func TestHealthIsOpenAndHonest(t *testing.T) {
	srv, hub, _ := setup(t, Config{})
	hub.Set("env1", up(1))
	res, err := http.Get(srv.URL + "/healthz")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var h struct {
		Status       string
		Connections  int
		Environments int
	}
	_ = json.NewDecoder(res.Body).Decode(&h)
	if res.StatusCode != 200 || h.Status != "ok" || h.Environments != 1 {
		t.Fatalf("unexpected health %+v", h)
	}
}

type fakeSource struct {
	loaded  []EnvUpdate
	drained chan []EnvUpdate
	changes chan struct{}
}

func (f *fakeSource) LoadAll(context.Context) ([]EnvUpdate, error) { return f.loaded, nil }
func (f *fakeSource) Drain(context.Context) ([]EnvUpdate, bool, error) {
	select {
	case d := <-f.drained:
		return d, len(f.drained) > 0, nil
	default:
		return nil, false, nil
	}
}
func (f *fakeSource) Changes(context.Context) <-chan struct{} { return f.changes }

func TestSyncLoadsThenFollowsChanges(t *testing.T) {
	hub := NewHub(0)
	src := &fakeSource{
		loaded:  []EnvUpdate{{EnvironmentID: "e", Update: up(1)}},
		drained: make(chan []EnvUpdate, 1),
		changes: make(chan struct{}, 1),
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go Sync(ctx, src, hub, time.Hour, nil)

	waitFor := func(v uint64) {
		t.Helper()
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			if u, ok := hub.Latest("e"); ok && u.Version == v {
				return
			}
			time.Sleep(5 * time.Millisecond)
		}
		t.Fatalf("hub never reached v%d", v)
	}
	waitFor(1) // loaded at start
	src.drained <- []EnvUpdate{{EnvironmentID: "e", Update: up(2)}}
	src.changes <- struct{}{}
	waitFor(2) // picked up after a change notice
}

func TestARevokedKeyLosesItsOpenStream(t *testing.T) {
	srv, hub, st := setup(t, Config{AuthCacheTTL: 60 * time.Millisecond, PingEvery: time.Hour})
	hub.Set("env1", up(1))
	_, ch := open(t, srv, goodKey, "")
	if e := next(t, ch); e.Name != "snapshot" {
		t.Fatalf("%+v", e)
	}
	st.revoked.Store(true)
	var reset bool
	deadline := time.After(3 * time.Second)
	for !reset {
		select {
		case e, ok := <-ch:
			if !ok {
				t.Fatal("the stream ended without saying why")
			}
			reset = e.Name == "reset" && strings.Contains(string(e.Data), "revoked")
		case <-deadline:
			t.Fatal("a revoked key must lose its stream")
		}
	}
	if c, _ := hub.Stats(); c != 0 {
		time.Sleep(50 * time.Millisecond)
		if c, _ := hub.Stats(); c != 0 {
			t.Fatalf("the slot must be freed, %d connections", c)
		}
	}
}

func TestRefusedKeysAreRememberedBrieflySoJunkDoesNotHitTheDatabase(t *testing.T) {
	srv, _, st := setup(t, Config{NegativeAuthTTL: 200 * time.Millisecond})
	before := st.calls.Load()
	for i := 0; i < 20; i++ {
		res, _ := open(t, srv, "tg_live_junkjunkjunkjunkjunkjunkjunkjunkjunkjunkjunk", "")
		if res.StatusCode != 401 {
			t.Fatalf("want 401, got %d", res.StatusCode)
		}
	}
	if got := st.calls.Load() - before; got != 1 {
		t.Fatalf("twenty tries with one bad key should cost one lookup, got %d", got)
	}
	time.Sleep(250 * time.Millisecond)
	open(t, srv, "tg_live_junkjunkjunkjunkjunkjunkjunkjunkjunkjunkjunk", "")
	if got := st.calls.Load() - before; got != 2 {
		t.Fatalf("after the memory expires the key is looked up again, got %d lookups", got)
	}
}

func TestOneKeyCannotUseEverySlotWhenALimitIsSet(t *testing.T) {
	h := NewHub(10)
	h.SetMaxPerKey(2)
	a1, _ := h.SubscribeKey("e", "key-a")
	a2, _ := h.SubscribeKey("e", "key-a")
	if _, err := h.SubscribeKey("e", "key-a"); err != ErrFull {
		t.Fatalf("a third connection on one key must be refused, got %v", err)
	}
	if b, err := h.SubscribeKey("e", "key-b"); err != nil {
		t.Fatalf("another key still has room: %v", err)
	} else {
		b.Close()
	}
	a1.Close()
	if _, err := h.SubscribeKey("e", "key-a"); err != nil {
		t.Fatalf("a freed slot is usable: %v", err)
	}
	a2.Close()
	h2 := NewHub(0)
	for i := 0; i < 50; i++ {
		if _, err := h2.SubscribeKey("e", "same"); err != nil {
			t.Fatal("with no limit set one key can hold many connections: a fleet shares a key")
		}
	}
}
