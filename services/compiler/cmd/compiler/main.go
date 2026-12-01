// Command compiler runs the Tollgate compiler service.
package main

import (
	"crypto/ecdsa"
	"log"
	"net/http"
	"os"
	"time"

	"github.com/tollgate/tollgate/services/compiler"
)

func main() {
	addr := env("TG_COMPILER_ADDR", "127.0.0.1:8081")
	keyFile := env("TG_SIGNING_KEY_FILE", "tollgate-signing-key.pem")

	key, err := loadOrCreateKey(keyFile)
	if err != nil {
		log.Fatalf("signing key: %v", err)
	}
	pub, _ := compiler.EncodePublicKey(&key.PublicKey)
	log.Printf("compiler listening on %s\npublic key:\n%s", addr, pub)

	srv := &http.Server{
		Addr:              addr,
		Handler:           compiler.Handler(key),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      30 * time.Second,
	}
	log.Fatal(srv.ListenAndServe())
}

func env(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

// loadOrCreateKey reads the PEM signing key, or makes one on first start and saves it
// with owner-only permissions. In Azure this becomes Key Vault. TODO(phase-2).
func loadOrCreateKey(path string) (*ecdsa.PrivateKey, error) {
	if b, err := os.ReadFile(path); err == nil {
		return compiler.ParsePrivateKey(b)
	} else if !os.IsNotExist(err) {
		return nil, err
	}
	k, err := compiler.GenerateKey()
	if err != nil {
		return nil, err
	}
	pem, err := compiler.EncodePrivateKey(k)
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(path, pem, 0o600); err != nil {
		return nil, err
	}
	log.Printf("created a new signing key at %s", path)
	return k, nil
}
