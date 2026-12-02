// Package relay streams signed bundles from the control plane to SDKs and gateways.
//
// It holds the newest bundle of every environment in memory and pushes it to each connected
// client over Server-Sent Events. A client only ever needs the newest version, so a slow client
// is never queued behind old ones: it skips to the latest.
//
// TODO(phase-2): send small deltas instead of the whole bundle (SPEC section 6).
// TODO(phase-3): Scale mode reads a Kafka topic instead of Postgres (ADR 0003, ADR 0004).
package relay

import (
	"context"
	"errors"
)

// Name is the component name, used by tests and version output.
const Name = "services/relay"

// Principal is who an SDK key belongs to.
type Principal struct {
	TenantID      string
	EnvironmentID string
	KeyID         string
}

// Update is one signed bundle. The field names match the compiler's Signed type and the answer
// of policy-api, so a client can decode all of them the same way.
type Update struct {
	Version   uint64 `json:"version"`
	KeyID     string `json:"keyId"`
	Hash      string `json:"hash"`
	Signature string `json:"signature"`
	Bundle    []byte `json:"bundle"` // base64 on the wire
}

// EnvUpdate is an Update with the environment it belongs to.
type EnvUpdate struct {
	EnvironmentID string
	Update
}

// ErrUnauthorized means the key is unknown, revoked or malformed.
var ErrUnauthorized = errors.New("unauthorized")

// Store answers who a key belongs to.
type Store interface {
	Authenticate(ctx context.Context, secret string) (Principal, error)
}

// Source is where bundles come from.
type Source interface {
	// LoadAll returns the newest bundle of every environment.
	LoadAll(ctx context.Context) ([]EnvUpdate, error)
	// Drain returns bundles announced since the last call and marks those events as handled.
	// more is true when it stopped at its batch limit and there may be more waiting.
	Drain(ctx context.Context) (updates []EnvUpdate, more bool, err error)
	// Changes sends a value when something new may be waiting. It never blocks the sender.
	Changes(ctx context.Context) <-chan struct{}
}
