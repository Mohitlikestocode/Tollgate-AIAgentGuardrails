package relay

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"time"

	"github.com/valkey-io/valkey-go"
)

// ValkeyAuthCache puts a Valkey (or Redis) cache in front of a Store, shared by every relay replica. After a relay
// restart or a reconnect storm, the first relay to look a key up pays for the database round trip and the others read the
// answer from Valkey. Only good answers are shared. A key is stored under a hash of its secret, never the secret itself.
//
// Valkey is an optimisation and nothing more: when it is down or slow, lookups go straight to the inner store.
// A revoked key can keep working until its cached answer expires (TTL), the same trade as the relay's own cache.
type ValkeyAuthCache struct {
	inner  Store
	client valkey.Client
	ttl    time.Duration
	prefix string
}

// NewValkeyAuthCache connects to Valkey. addr is host:port.
func NewValkeyAuthCache(inner Store, addr, password string, ttl time.Duration) (*ValkeyAuthCache, error) {
	if ttl <= 0 {
		ttl = 30 * time.Second
	}
	c, err := valkey.NewClient(valkey.ClientOption{InitAddress: []string{addr}, Password: password, DisableCache: true})
	if err != nil {
		return nil, err
	}
	return &ValkeyAuthCache{inner: inner, client: c, ttl: ttl, prefix: "tollgate:auth:"}, nil
}

// Close disconnects from Valkey.
func (v *ValkeyAuthCache) Close() { v.client.Close() }

func (v *ValkeyAuthCache) key(secret string) string {
	sum := sha256.Sum256([]byte(secret))
	return v.prefix + hex.EncodeToString(sum[:])
}

// Authenticate implements Store.
func (v *ValkeyAuthCache) Authenticate(ctx context.Context, secret string) (Principal, error) {
	k := v.key(secret)
	short, cancel := context.WithTimeout(ctx, 200*time.Millisecond) // a slow cache must not slow the relay down
	raw, err := v.client.Do(short, v.client.B().Get().Key(k).Build()).ToString()
	cancel()
	if err == nil {
		var p Principal
		if json.Unmarshal([]byte(raw), &p) == nil && p.TenantID != "" && p.EnvironmentID != "" {
			return p, nil
		}
	}
	p, err := v.inner.Authenticate(ctx, secret)
	if err != nil {
		return p, err // a refused key is never shared
	}
	if b, mErr := json.Marshal(p); mErr == nil {
		short, cancel := context.WithTimeout(ctx, 200*time.Millisecond)
		_ = v.client.Do(short, v.client.B().Set().Key(k).Value(string(b)).Ex(v.ttl).Build()).Error()
		cancel()
	}
	return p, nil
}

var _ Store = (*ValkeyAuthCache)(nil)

// ErrCacheUnavailable is returned by helpers when Valkey cannot be reached. Authenticate never returns it.
var ErrCacheUnavailable = errors.New("the shared cache is not reachable")
