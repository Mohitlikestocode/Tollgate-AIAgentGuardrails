package compiler

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"sort"
)

// TODO(phase-2): signing, cohorts and the canary item shape are Phase 2 work built early
// because the relay and SDK in Phase 1 need a fixed wire format (ADR 0008, ADR 0009).

// MaxVersion is the largest bundle version. It stays below 2^53 so JavaScript clients
// (the console) can hold it without losing digits.
const MaxVersion = 1<<53 - 1

// Modes of a guardrail inside a bundle.
const (
	ModeEnforce = "enforce"
	ModeShadow  = "shadow"
)

// VersionRef is one version of a guardrail with the full spec, so a client can run it
// without asking anyone.
type VersionRef struct {
	Version int  `json:"version"`
	Spec    Spec `json:"spec"`
}

// Item is one guardrail in a bundle.
//
// Baseline is the version everyone outside the cohort gets. Candidate is the version
// being rolled out. In enforce mode, an agent inside the first Percent of buckets gets
// Candidate and everyone else gets Baseline. In shadow mode, everyone gets Baseline
// enforced and Candidate runs on every call, logged but never changing the outcome, and
// Percent must be 0. In steady state there is only a Baseline.
type Item struct {
	Key       string      `json:"key"`
	Baseline  *VersionRef `json:"baseline,omitempty"`
	Candidate *VersionRef `json:"candidate,omitempty"`
	Mode      string      `json:"mode"`
	Percent   int         `json:"percent"`
}

// Resolve says which version an agent enforces and which one only runs in shadow.
// Either result can be nil, meaning there is nothing to run.
func (it Item) Resolve(agentID string) (enforce, shadow *VersionRef) {
	if it.Mode == ModeShadow {
		return it.Baseline, it.Candidate
	}
	if it.Candidate != nil && InCohort(it.Key, agentID, it.Percent) {
		return it.Candidate, nil
	}
	return it.Baseline, nil
}

// Bundle is everything one environment needs. Version only goes up.
type Bundle struct {
	Tenant      string `json:"tenant"`
	Environment string `json:"environment"`
	KeyID       string `json:"keyId"`
	Version     uint64 `json:"version"`
	Items       []Item `json:"items"`
}

// Signed is a bundle as it travels: the exact bytes that were signed, their hash and a signature.
// Receivers verify the bytes they got. They never rebuild or re-encode the JSON.
type Signed struct {
	Bundle    []byte `json:"bundle"`    // base64 on the wire (encoding/json default for []byte)
	Hash      string `json:"hash"`      // hex SHA-256 of Bundle
	Signature string `json:"signature"` // base64 ASN.1 ECDSA P-256 signature, see signedDigest
}

// domain separates bundle signatures from any other use of the same key.
const domain = "tollgate-bundle-v1\x00"

func signedDigest(raw []byte) [32]byte {
	return sha256.Sum256(append([]byte(domain), raw...))
}

// Build checks a bundle, encodes it in a fixed order and signs it.
func Build(b Bundle, key *ecdsa.PrivateKey) (*Signed, error) {
	if b.Tenant == "" || b.Environment == "" {
		return nil, errors.New("the bundle needs a tenant and an environment")
	}
	if b.Version == 0 || b.Version > MaxVersion {
		return nil, fmt.Errorf("the bundle version must be from 1 to %d", uint64(MaxVersion))
	}
	items := append([]Item(nil), b.Items...)
	sort.Slice(items, func(i, j int) bool { return items[i].Key < items[j].Key })
	for i, it := range items {
		if i > 0 && it.Key == items[i-1].Key {
			return nil, fmt.Errorf("guardrail %q appears twice in one bundle", it.Key)
		}
		if err := checkItem(it); err != nil {
			return nil, err
		}
	}
	b.Items = items

	raw, err := json.Marshal(b)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(raw)
	d := signedDigest(raw)
	sig, err := ecdsa.SignASN1(rand.Reader, key, d[:])
	if err != nil {
		return nil, err
	}
	return &Signed{
		Bundle:    raw,
		Hash:      hex.EncodeToString(sum[:]),
		Signature: base64.StdEncoding.EncodeToString(sig),
	}, nil
}

func checkItem(it Item) error {
	if it.Baseline == nil && it.Candidate == nil {
		return fmt.Errorf("guardrail %q has no version", it.Key)
	}
	if it.Percent < 0 || it.Percent > 100 {
		return fmt.Errorf("guardrail %q has percent %d, want 0 to 100", it.Key, it.Percent)
	}
	switch it.Mode {
	case ModeShadow:
		if it.Percent != 0 {
			return fmt.Errorf("guardrail %q is in shadow mode, so its percent must be 0", it.Key)
		}
		if it.Candidate == nil {
			return fmt.Errorf("guardrail %q is in shadow mode but has no candidate to test", it.Key)
		}
	case ModeEnforce:
		if it.Candidate == nil && it.Percent != 0 {
			return fmt.Errorf("guardrail %q has a percent but no candidate", it.Key)
		}
		if it.Candidate != nil && it.Percent == 0 {
			return fmt.Errorf("guardrail %q has a candidate at 0 percent. Use shadow mode to test without enforcing", it.Key)
		}
	default:
		return fmt.Errorf("guardrail %q has mode %q, want enforce or shadow", it.Key, it.Mode)
	}
	return nil
}

// VerifyOpts says what the receiver expects. Every field is required, so a caller cannot
// forget a check: a dev bundle must not pass as prod, and one tenant's bundle must not
// pass as another's.
type VerifyOpts struct {
	Tenant      string
	Environment string
	// NewerThan is the version the receiver already holds, or 0 if none. The bundle must be higher.
	NewerThan uint64
}

// Verify checks the hash, the signature, the scope and the version order, then decodes the bundle.
func Verify(s *Signed, pub *ecdsa.PublicKey, o VerifyOpts) (*Bundle, error) {
	if o.Tenant == "" || o.Environment == "" {
		return nil, errors.New("verify needs the expected tenant and environment")
	}
	sum := sha256.Sum256(s.Bundle)
	if hex.EncodeToString(sum[:]) != s.Hash {
		return nil, errors.New("bundle hash does not match its bytes")
	}
	sig, err := base64.StdEncoding.DecodeString(s.Signature)
	if err != nil {
		return nil, errors.New("bundle signature is not valid base64")
	}
	d := signedDigest(s.Bundle)
	if !ecdsa.VerifyASN1(pub, d[:], sig) {
		return nil, errors.New("bundle signature is not valid")
	}
	var b Bundle
	if err := json.Unmarshal(s.Bundle, &b); err != nil {
		return nil, fmt.Errorf("bundle is not valid JSON: %w", err)
	}
	if b.Tenant != o.Tenant || b.Environment != o.Environment {
		return nil, fmt.Errorf("bundle is for %s/%s, not %s/%s", b.Tenant, b.Environment, o.Tenant, o.Environment)
	}
	if b.Version <= o.NewerThan {
		return nil, fmt.Errorf("bundle version %d is not newer than the %d already held", b.Version, o.NewerThan)
	}
	return &b, nil
}

// KeyID is the first 8 bytes of the SHA-256 of the public key, in hex. It names a key
// without carrying it.
func KeyID(pub *ecdsa.PublicKey) string {
	der, err := x509.MarshalPKIXPublicKey(pub)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(der)
	return hex.EncodeToString(sum[:8])
}

// GenerateKey makes a new P-256 signing key.
func GenerateKey() (*ecdsa.PrivateKey, error) {
	return ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
}

// EncodePrivateKey writes a key as PEM (PKCS#8).
func EncodePrivateKey(k *ecdsa.PrivateKey) ([]byte, error) {
	der, err := x509.MarshalPKCS8PrivateKey(k)
	if err != nil {
		return nil, err
	}
	return pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}), nil
}

// ParsePrivateKey reads a PEM (PKCS#8) P-256 key.
func ParsePrivateKey(p []byte) (*ecdsa.PrivateKey, error) {
	blk, _ := pem.Decode(p)
	if blk == nil {
		return nil, errors.New("no PEM block found in the signing key")
	}
	k, err := x509.ParsePKCS8PrivateKey(blk.Bytes)
	if err != nil {
		return nil, err
	}
	ec, ok := k.(*ecdsa.PrivateKey)
	if !ok || ec.Curve != elliptic.P256() {
		return nil, errors.New("the signing key must be ECDSA P-256")
	}
	return ec, nil
}

// EncodePublicKey writes a public key as PEM (PKIX).
func EncodePublicKey(k *ecdsa.PublicKey) ([]byte, error) {
	der, err := x509.MarshalPKIXPublicKey(k)
	if err != nil {
		return nil, err
	}
	return pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}), nil
}

// ParsePublicKey reads a PEM (PKIX) P-256 public key.
func ParsePublicKey(p []byte) (*ecdsa.PublicKey, error) {
	blk, _ := pem.Decode(p)
	if blk == nil {
		return nil, errors.New("no PEM block found in the public key")
	}
	k, err := x509.ParsePKIXPublicKey(blk.Bytes)
	if err != nil {
		return nil, err
	}
	ec, ok := k.(*ecdsa.PublicKey)
	if !ok || ec.Curve != elliptic.P256() {
		return nil, errors.New("the public key must be ECDSA P-256")
	}
	return ec, nil
}
