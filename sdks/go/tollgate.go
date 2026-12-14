// Package tollgate is the Go SDK. It keeps the newest signed bundle for one environment in memory,
// so a check never needs the network.
//
// Start order (SPEC section 8): read the disk cache, then connect to the relay. If the relay is
// down the SDK keeps using the last good bundle and keeps trying to reconnect.
//
// Every bundle is checked before it is used: the signature must match the pinned public key, the
// bundle must be for this tenant and environment, and its version must be newer than the one held.
// A bundle that fails any check is dropped and the last good one stays in place.
//
// Check evaluates a call locally with the shared evaluator, so it needs no network.
package tollgate

import (
	"context"
	"crypto/ecdsa"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync/atomic"
	"time"

	"github.com/tollgate/tollgate/services/compiler"
	"github.com/tollgate/tollgate/services/evaluator"
)

// Name is the component name, used by tests and version output.
const Name = "sdks/go"

// Options configures a Client.
type Options struct {
	// RelayURL is the relay's base address, for example https://relay.example.com.
	RelayURL string
	// SDKKey is the key made for this environment (tg_live_...).
	SDKKey string
	// PublicKeyPEM is the compiler's public key, pinned by you. Do not fetch it from the relay.
	PublicKeyPEM []byte
	// TenantID and EnvironmentID are the ids a bundle must name. Creating the SDK key shows both.
	TenantID      string
	EnvironmentID string
	// MinVersion is the oldest bundle version you will ever accept, even on a first start with no cache. Without it a
	// fresh client takes whatever validly signed bundle it is given first, including an old and weaker one.
	// Raise it when you retire old bundles. 0 means no floor.
	MinVersion uint64
	// Classifier scores text for classifier rules (see evaluator.NewHTTPClassifier). Nil means classifier rules follow
	// their failure mode.
	Classifier evaluator.Classifier
	// CachePath is where the last good bundle is kept so a restart works with the relay down.
	// Empty means no cache.
	CachePath string

	// OnUpdate is called after a new bundle has been verified and installed.
	OnUpdate func(version uint64)
	// OnReject is called when a bundle fails a check. The last good bundle stays in place.
	OnReject func(version uint64, err error)

	HTTPClient *http.Client
	Logger     *slog.Logger
	// IdleTimeout reconnects if nothing, not even a heartbeat, arrives for this long. Default 60s.
	IdleTimeout time.Duration
	// BackoffBase and BackoffMax shape the reconnect delay. Defaults 500ms and 30s.
	BackoffBase time.Duration
	BackoffMax  time.Duration
}

// Client holds the current bundle for one environment.
type Client struct {
	opts  Options
	pub   *ecdsa.PublicKey
	keyID string
	log   *slog.Logger

	eval     *evaluator.Evaluator
	current  atomic.Pointer[compiler.Bundle]
	rejected atomic.Int64
}

// New checks the options and loads the disk cache. It does not touch the network.
func New(o Options) (*Client, error) {
	switch {
	case o.RelayURL == "":
		return nil, errors.New("RelayURL is required")
	case !strings.HasPrefix(o.SDKKey, "tg_live_"):
		return nil, errors.New("SDKKey must be a Tollgate key starting with tg_live_")
	case o.TenantID == "" || o.EnvironmentID == "":
		return nil, errors.New("TenantID and EnvironmentID are required: they decide which bundles you accept")
	}
	pub, err := compiler.ParsePublicKey(o.PublicKeyPEM)
	if err != nil {
		return nil, fmt.Errorf("PublicKeyPEM: %w", err)
	}
	if o.HTTPClient == nil {
		// No overall timeout: the stream is long lived. Dialing and headers still time out.
		o.HTTPClient = &http.Client{
			Transport: &http.Transport{
				Proxy:                 http.ProxyFromEnvironment,
				TLSHandshakeTimeout:   10 * time.Second,
				ResponseHeaderTimeout: 15 * time.Second,
			},
			// The SDK key is sent as a header. Never follow a redirect with it.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		}
	}
	if o.Logger == nil {
		o.Logger = slog.Default()
	}
	if o.IdleTimeout <= 0 {
		o.IdleTimeout = 60 * time.Second
	}
	if o.BackoffBase <= 0 {
		o.BackoffBase = 500 * time.Millisecond
	}
	if o.BackoffMax <= 0 {
		o.BackoffMax = 30 * time.Second
	}
	c := &Client{opts: o, pub: pub, keyID: compiler.KeyID(pub), log: o.Logger, eval: evaluator.New(nil)}
	c.eval.Classifier = o.Classifier
	c.loadCache()
	return c, nil
}

// Bundle returns the current verified bundle, or nil if none has been received or cached yet.
// The result must be treated as read only. It is replaced, never changed.
func (c *Client) Bundle() *compiler.Bundle { return c.current.Load() }

// Version is the version of the current bundle, or 0 if there is none.
func (c *Client) Version() uint64 {
	if b := c.current.Load(); b != nil {
		return b.Version
	}
	return 0
}

// Check decides what happens to a tool call using the current bundle. With no bundle yet the call is allowed:
// a new environment enforces nothing (observe mode). Every rule that ran is listed in the result's Decisions.
func (c *Client) Check(call evaluator.Call) evaluator.Result {
	return c.eval.Evaluate(c.current.Load(), call)
}

// Rejected counts bundles that failed a check.
func (c *Client) Rejected() int64 { return c.rejected.Load() }

// Resolve says which version of a rule an agent enforces, and which one only runs in shadow.
// Both can be nil: nothing is enforced for that agent, or there is nothing to watch.
// ok is false if the bundle has no such rule.
func (c *Client) Resolve(ruleKey, agentID string) (enforce, shadow *compiler.VersionRef, ok bool) {
	b := c.current.Load()
	if b == nil {
		return nil, nil, false
	}
	for _, it := range b.Items {
		if it.Key == ruleKey {
			e, s := it.Resolve(agentID)
			return e, s, true
		}
	}
	return nil, nil, false
}

// install verifies a bundle and, if it is good, makes it current. It returns an error when the
// bundle is refused. A bundle that is not newer than the current one is refused too.
func (c *Client) install(s *compiler.Signed, fromCache bool) error {
	newerThan := c.Version()
	if floor := c.opts.MinVersion; floor > 0 && newerThan < floor-1 {
		newerThan = floor - 1
	}
	b, err := compiler.Verify(s, c.pub, compiler.VerifyOpts{
		Tenant: c.opts.TenantID, Environment: c.opts.EnvironmentID, NewerThan: newerThan,
	})
	if err != nil {
		return err
	}
	// The key id inside the bundle must be the pinned key's. Verify already proved the signature, so this
	// only catches a bundle that names a key we do not trust, which should not be signed at all.
	if b.KeyID != c.keyID {
		return fmt.Errorf("bundle was signed by key %q, but this SDK pins %q", b.KeyID, c.keyID)
	}
	// Save before the new version is visible, so that a restart never has less than what Version() reported.
	if !fromCache {
		c.saveCache(s)
	}
	c.current.Store(b)
	if !fromCache {
		if c.opts.OnUpdate != nil {
			c.opts.OnUpdate(b.Version)
		}
	}
	return nil
}

// accept handles a bundle that came from the relay.
func (c *Client) accept(version uint64, s *compiler.Signed) {
	if version != 0 && version <= c.Version() {
		return // already have it or newer: nothing to say, this is normal after a reconnect
	}
	if err := c.install(s, false); err != nil {
		c.rejected.Add(1)
		c.log.Error("bundle refused, keeping the last good one", "version", version, "err", err)
		if c.opts.OnReject != nil {
			c.opts.OnReject(version, err)
		}
	}
}

// Start connects to the relay and keeps the bundle current until ctx ends. It blocks, so run it in a goroutine.
// It never gives up: errors only make it wait longer before the next try.
func (c *Client) Start(ctx context.Context) {
	failures := 0
	for ctx.Err() == nil {
		start := time.Now()
		retryAfter, gotData, err := c.streamOnce(ctx)
		if ctx.Err() != nil {
			return
		}
		// A connection that delivered something counts as healthy, so the next wait starts small again.
		if gotData || time.Since(start) > c.opts.BackoffMax {
			failures = 0
		} else {
			failures++
		}
		wait := Backoff(failures, c.opts.BackoffBase, c.opts.BackoffMax)
		if retryAfter > wait {
			wait = retryAfter
		}
		c.log.Warn("relay connection ended, will retry", "err", err, "in", wait)
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
	}
}
