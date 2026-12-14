package relay

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Config tunes the server. The defaults are limits and intervals, not measured results.
type Config struct {
	// PingEvery is the heartbeat interval. SPEC section 6 asks for 25 seconds, under typical load balancer idle timeouts.
	PingEvery time.Duration
	// WriteTimeout ends a connection whose client stops reading.
	WriteTimeout time.Duration
	// AuthCacheTTL is how long a key lookup is remembered. A revoked key can keep working for this long.
	AuthCacheTTL time.Duration
	// MaxAuthCache bounds the key cache.
	MaxAuthCache int
	// NegativeAuthTTL is how long a key that was refused is remembered, so a flood of bad keys does not become a
	// flood of database queries. Default 5 seconds.
	NegativeAuthTTL time.Duration
	Logger          *slog.Logger
}

func (c *Config) defaults() {
	if c.PingEvery <= 0 {
		c.PingEvery = 25 * time.Second
	}
	if c.WriteTimeout <= 0 {
		c.WriteTimeout = 10 * time.Second
	}
	if c.AuthCacheTTL <= 0 {
		c.AuthCacheTTL = 30 * time.Second
	}
	if c.MaxAuthCache <= 0 {
		c.MaxAuthCache = 10000
	}
	if c.NegativeAuthTTL <= 0 {
		c.NegativeAuthTTL = 5 * time.Second
	}
	if c.Logger == nil {
		c.Logger = slog.Default()
	}
}

// Server serves the SSE stream and the polling endpoint.
type Server struct {
	store Store
	hub   *Hub
	cfg   Config
	// Sink receives decisions from gateways. Without one, the decisions endpoint answers 501.
	Sink Sink

	mu    sync.Mutex
	cache map[[32]byte]cached

	// Decoded bundles for the OFREP endpoints, one per environment.
	ofrep sync.Map

	// Counters for /metrics. They only go up.
	authFailures, decisionsAccepted, decisionsRejected, decisionBatchesFailed atomic.Int64
}

type cached struct {
	p       Principal
	refused bool
	expires time.Time
}

// NewServer makes a server.
func NewServer(store Store, hub *Hub, cfg Config) *Server {
	cfg.defaults()
	return &Server{store: store, hub: hub, cfg: cfg, cache: map[[32]byte]cached{}}
}

// Handler returns the HTTP routes:
//
//	GET /healthz      open
//	GET /v1/stream    SSE, needs "Authorization: Bearer <sdk key>", resumes from Last-Event-ID
//	GET /v1/bundle    the newest bundle as JSON with an ETag, for clients that poll
//	POST /v1/decisions  gateways report decisions: {"decisions":[...]}, up to MaxDecisionBatch
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		conns, envs := s.hub.Stats()
		writeJSON(w, 200, map[string]any{"status": "ok", "connections": conns, "environments": envs})
	})
	mux.HandleFunc("GET /v1/stream", s.stream)
	mux.HandleFunc("GET /v1/bundle", s.bundle)
	mux.HandleFunc("POST /v1/decisions", s.decisions)
	mux.HandleFunc("POST /ofrep/v1/evaluate/flags/{key}", s.ofrepFlag)
	mux.HandleFunc("POST /ofrep/v1/evaluate/flags", s.ofrepAll)
	return mux
}

// lookup finds who a key belongs to. Answers are remembered briefly: a good key for AuthCacheTTL, a refused one for
// NegativeAuthTTL. A revoked key can keep working for up to AuthCacheTTL.
func (s *Server) lookup(ctx context.Context, secret string) (Principal, error) {
	sum := sha256.Sum256([]byte(secret))
	now := time.Now()
	s.mu.Lock()
	if c, ok := s.cache[sum]; ok && now.Before(c.expires) {
		s.mu.Unlock()
		if c.refused {
			return Principal{}, ErrUnauthorized
		}
		return c.p, nil
	}
	s.mu.Unlock()

	p, err := s.store.Authenticate(ctx, secret)
	if err != nil && !errors.Is(err, ErrUnauthorized) {
		return Principal{}, err // a database problem is not an answer about the key: do not remember it
	}
	s.mu.Lock()
	if len(s.cache) >= s.cfg.MaxAuthCache {
		for k := range s.cache { // drop an arbitrary entry: simple and bounded
			delete(s.cache, k)
			break
		}
	}
	if err != nil {
		s.cache[sum] = cached{refused: true, expires: now.Add(s.cfg.NegativeAuthTTL)}
	} else {
		s.cache[sum] = cached{p: p, expires: now.Add(s.cfg.AuthCacheTTL)}
	}
	s.mu.Unlock()
	return p, err
}

// authenticate checks the bearer key. It answers the client itself when the key is no good.
func (s *Server) authenticate(w http.ResponseWriter, r *http.Request) (Principal, bool) {
	auth := r.Header.Get("Authorization")
	secret := strings.TrimPrefix(auth, "Bearer ")
	// Cheap shape checks first, so junk never reaches the database.
	if !strings.HasPrefix(auth, "Bearer ") || !strings.HasPrefix(secret, "tg_live_") || len(secret) > 200 {
		s.authFailures.Add(1)
		writeJSON(w, 401, map[string]string{"code": "UNAUTHENTICATED", "message": "Send your SDK key as 'Authorization: Bearer tg_live_...'."})
		return Principal{}, false
	}
	p, err := s.lookup(r.Context(), secret)
	if err != nil {
		if errors.Is(err, ErrUnauthorized) {
			s.authFailures.Add(1)
			writeJSON(w, 401, map[string]string{"code": "UNAUTHENTICATED", "message": "This SDK key is not valid. It may have been revoked."})
		} else {
			s.cfg.Logger.Error("key lookup failed", "err", err)
			w.Header().Set("Retry-After", "5")
			writeJSON(w, 503, map[string]string{"code": "UNAVAILABLE", "message": "Cannot check keys right now. Keep using your last bundle and retry."})
		}
		return Principal{}, false
	}
	return p, true
}

func (s *Server) stream(w http.ResponseWriter, r *http.Request) {
	p, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	// The version the client already holds. Last-Event-ID is what a browser-style reconnect sends.
	held := uint64(0)
	if v := firstNonEmpty(r.Header.Get("Last-Event-ID"), r.URL.Query().Get("since")); v != "" {
		n, err := strconv.ParseUint(v, 10, 64)
		if err != nil {
			writeJSON(w, 400, map[string]string{"code": "INVALID_REQUEST", "message": "Last-Event-ID must be the bundle version you hold."})
			return
		}
		held = n
	}

	sub, err := s.hub.SubscribeKey(p.EnvironmentID, p.KeyID)
	if err != nil {
		w.Header().Set("Retry-After", "5")
		writeJSON(w, 503, map[string]string{"code": "RELAY_FULL", "message": "This relay is full. Retry shortly, with a random delay."})
		return
	}
	defer sub.Close()

	rc := http.NewResponseController(w)
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-cache")
	h.Set("X-Accel-Buffering", "no")
	w.WriteHeader(200)
	// Send the headers now. Without this a client of an environment with nothing published yet would wait
	// for the first heartbeat before it knows it is connected.
	_ = rc.SetWriteDeadline(time.Now().Add(s.cfg.WriteTimeout))
	if _, err := fmt.Fprint(w, ": connected\n\n"); err != nil || rc.Flush() != nil {
		return
	}

	write := func(event string, id uint64, data any) error {
		_ = rc.SetWriteDeadline(time.Now().Add(s.cfg.WriteTimeout))
		b, err := json.Marshal(data)
		if err != nil {
			return err
		}
		if id > 0 {
			_, err = fmt.Fprintf(w, "id: %d\nevent: %s\ndata: %s\n\n", id, event, b)
		} else {
			_, err = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, b)
		}
		if err != nil {
			return err
		}
		return rc.Flush()
	}

	// sendNewest sends the newest bundle if the client does not have it yet. Skipping straight to
	// the newest is what keeps a slow client from falling further and further behind.
	sendNewest := func() error {
		u, ok := s.hub.Latest(p.EnvironmentID)
		if !ok || u.Version == held {
			return nil
		}
		if u.Version < held {
			return write("reset", 0, map[string]string{"reason": "your version is newer than this relay's. Fetch a snapshot from the control plane."})
		}
		if err := write("snapshot", u.Version, u); err != nil {
			return err
		}
		held = u.Version
		return nil
	}

	if err := sendNewest(); err != nil {
		return
	}
	ping := time.NewTicker(s.cfg.PingEvery)
	defer ping.Stop()
	// A key is only checked when the stream opens, so check it again from time to time: a revoked key must not
	// keep an old stream alive. The answer usually comes from the cache, so this is one lookup per key, not per client.
	secret := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	recheck := time.NewTicker(s.cfg.AuthCacheTTL)
	defer recheck.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-sub.Wake():
			if err := sendNewest(); err != nil {
				return
			}
		case <-ping.C:
			if err := write("ping", 0, map[string]int64{"ts": time.Now().Unix()}); err != nil {
				return
			}
		case <-recheck.C:
			if _, err := s.lookup(r.Context(), secret); errors.Is(err, ErrUnauthorized) {
				_ = write("reset", 0, map[string]string{"reason": "this SDK key was revoked"})
				return
			}
		}
	}
}

func (s *Server) bundle(w http.ResponseWriter, r *http.Request) {
	p, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	u, ok := s.hub.Latest(p.EnvironmentID)
	if !ok {
		writeJSON(w, 404, map[string]string{"code": "NOT_FOUND", "message": "Nothing has been published to this environment yet."})
		return
	}
	etag := fmt.Sprintf(`"%d"`, u.Version)
	w.Header().Set("ETag", etag)
	w.Header().Set("Cache-Control", "no-cache")
	if r.Header.Get("If-None-Match") == etag {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	writeJSON(w, 200, u)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

// Sync loads every environment's newest bundle, then keeps the hub current from the source.
// A periodic reload is the safety net for anything a notification missed. It returns when ctx ends.
func Sync(ctx context.Context, src Source, hub *Hub, poll time.Duration, log *slog.Logger) {
	if log == nil {
		log = slog.Default()
	}
	if poll <= 0 {
		poll = 10 * time.Second
	}
	apply := func(updates []EnvUpdate) {
		for _, u := range updates {
			if hub.Set(u.EnvironmentID, u.Update) {
				log.Info("bundle loaded", "environment", u.EnvironmentID, "version", u.Version)
			}
		}
	}
	reload := func() {
		if ups, err := src.LoadAll(ctx); err != nil {
			log.Error("loading bundles failed", "err", err)
		} else {
			apply(ups)
		}
	}
	drain := func() {
		for ctx.Err() == nil {
			ups, more, err := src.Drain(ctx)
			if err != nil {
				log.Error("reading events failed", "err", err)
				return
			}
			apply(ups)
			if !more {
				return
			}
		}
	}

	changes := src.Changes(ctx)
	reload()
	drain()
	tick := time.NewTicker(poll)
	defer tick.Stop()
	n := 0
	for {
		select {
		case <-ctx.Done():
			return
		case <-changes:
			drain()
		case <-tick.C:
			n++
			drain()
			if n%6 == 0 {
				reload()
			}
		}
	}
}
