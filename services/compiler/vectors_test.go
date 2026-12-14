package compiler

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"os"
	"strings"
	"testing"
)

// conformance/signed-bundle.json lets every SDK prove it accepts and refuses the same bundles as the Go reference.
// The keys in it are throwaway test keys. Regenerate with TG_WRITE_VECTORS=1 go test ./services/compiler -run SignedBundleVectors.

type wireSigned struct {
	Bundle    string `json:"bundle"` // base64
	Hash      string `json:"hash"`
	Signature string `json:"signature"`
}

type signedCase struct {
	Name        string     `json:"name"`
	Signed      wireSigned `json:"signed"`
	Key         string     `json:"key"` // "pinned" or "other"
	Tenant      string     `json:"tenant"`
	Environment string     `json:"environment"`
	NewerThan   uint64     `json:"newerThan"`
	Accept      bool       `json:"accept"`
	Version     uint64     `json:"version,omitempty"`
}

type signedVectors struct {
	Description string       `json:"description"`
	PinnedKey   string       `json:"pinnedPublicKey"`
	OtherKey    string       `json:"otherPublicKey"`
	KeyID       string       `json:"keyId"`
	Cases       []signedCase `json:"cases"`
}

const signedVectorPath = "../../conformance/signed-bundle.json"

func writeSignedVectors(t *testing.T) {
	flags, err := os.ReadFile("../../conformance/flags.json")
	if err != nil {
		t.Fatal(err)
	}
	var f struct {
		Bundle Bundle `json:"bundle"`
	}
	if err := json.Unmarshal(flags, &f); err != nil {
		t.Fatal(err)
	}
	key, _ := GenerateKey()
	other, _ := GenerateKey()
	pinPEM, _ := EncodePublicKey(&key.PublicKey)
	otherPEM, _ := EncodePublicKey(&other.PublicKey)
	b := f.Bundle
	b.Tenant, b.Environment, b.Version, b.KeyID = "t1", "prod", 7, KeyID(&key.PublicKey)
	s, err := Build(b, key)
	if err != nil {
		t.Fatal(err)
	}
	wire := func(raw []byte, hash, sig string) wireSigned {
		return wireSigned{Bundle: base64.StdEncoding.EncodeToString(raw), Hash: hash, Signature: sig}
	}
	good := wire(s.Bundle, s.Hash, s.Signature)
	tampered := append([]byte(nil), s.Bundle...)
	tampered[len(tampered)/2] ^= 0x01
	// A bundle for another environment, properly signed: only the scope check can refuse it.
	devB := b
	devB.Environment = "dev"
	dev, _ := Build(devB, key)
	// Signed by a key we do not pin.
	foreign, _ := Build(b, other)
	v := signedVectors{
		Description: "Signed bundle vectors. Verify: sha256(bundle) equals hash, then ECDSA P-256 (ASN.1 DER) over sha256 of the text tollgate-bundle-v1, a zero byte, and the bundle bytes, then tenant, environment and version order.",
		PinnedKey:   string(pinPEM), OtherKey: string(otherPEM), KeyID: b.KeyID,
		Cases: []signedCase{
			{Name: "a good bundle is accepted", Signed: good, Key: "pinned", Tenant: "t1", Environment: "prod", Accept: true, Version: 7},
			{Name: "a newer bundle than the one held is accepted", Signed: good, Key: "pinned", Tenant: "t1", Environment: "prod", NewerThan: 6, Accept: true, Version: 7},
			{Name: "the same version again is refused", Signed: good, Key: "pinned", Tenant: "t1", Environment: "prod", NewerThan: 7},
			{Name: "an older version is refused", Signed: good, Key: "pinned", Tenant: "t1", Environment: "prod", NewerThan: 9},
			{Name: "a changed byte is refused", Signed: wire(tampered, s.Hash, s.Signature), Key: "pinned", Tenant: "t1", Environment: "prod"},
			{Name: "a changed byte with a fixed hash is refused by the signature", Signed: wire(tampered, hashHex(tampered), s.Signature), Key: "pinned", Tenant: "t1", Environment: "prod"},
			{Name: "a signature from another key is refused", Signed: wire(foreign.Bundle, foreign.Hash, foreign.Signature), Key: "pinned", Tenant: "t1", Environment: "prod"},
			{Name: "the right key but not the pinned one is refused", Signed: good, Key: "other", Tenant: "t1", Environment: "prod"},
			{Name: "a bundle for another tenant is refused", Signed: good, Key: "pinned", Tenant: "t2", Environment: "prod"},
			{Name: "a signed dev bundle does not pass as prod", Signed: wire(dev.Bundle, dev.Hash, dev.Signature), Key: "pinned", Tenant: "t1", Environment: "prod"},
			{Name: "a signature that is not base64 is refused", Signed: wire(s.Bundle, s.Hash, "%%%"), Key: "pinned", Tenant: "t1", Environment: "prod"},
		},
	}
	out, _ := json.MarshalIndent(v, "", "  ")
	if err := os.WriteFile(signedVectorPath, append(out, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestSignedBundleVectors(t *testing.T) {
	if os.Getenv("TG_WRITE_VECTORS") == "1" {
		writeSignedVectors(t)
	}
	raw, err := os.ReadFile(signedVectorPath)
	if err != nil {
		t.Fatal(err)
	}
	var v signedVectors
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	pinned, err := ParsePublicKey([]byte(v.PinnedKey))
	if err != nil {
		t.Fatal(err)
	}
	other, err := ParsePublicKey([]byte(v.OtherKey))
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range v.Cases {
		body, err := base64.StdEncoding.DecodeString(c.Signed.Bundle)
		if err != nil {
			t.Fatalf("%s: %v", c.Name, err)
		}
		pub := pinned
		if c.Key == "other" {
			pub = other
		}
		b, err := Verify(&Signed{Bundle: body, Hash: c.Signed.Hash, Signature: c.Signed.Signature}, pub,
			VerifyOpts{Tenant: c.Tenant, Environment: c.Environment, NewerThan: c.NewerThan})
		if c.Accept {
			if err != nil || b.Version != c.Version || b.KeyID != v.KeyID {
				t.Errorf("%s: want accepted, got %v", c.Name, err)
			}
		} else if err == nil {
			t.Errorf("%s: want refused, was accepted", c.Name)
		}
	}
	if !strings.Contains(v.PinnedKey, "PUBLIC KEY") {
		t.Fatal("the vector needs a public key")
	}
}

func hashHex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}
