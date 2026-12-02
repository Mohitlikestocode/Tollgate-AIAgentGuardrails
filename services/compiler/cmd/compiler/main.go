// Command compiler runs the Tollgate compiler service.
//
//	TG_COMPILER_TOKEN     required, at least 32 characters. policy-api sends it as a bearer token.
//	TG_SIGNING_KEY_FILE   path of the ECDSA P-256 signing key (PEM). Created on first start if missing.
//	TG_COMPILER_ADDR      listen address, default 127.0.0.1:8081 (keep it private)
package main

import (
	"crypto/ecdsa"
	"errors"
	"github.com/tollgate/tollgate/internal/health"
	"io/fs"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"github.com/tollgate/tollgate/services/compiler"
)

func main() {
	addr := env("TG_COMPILER_ADDR", "127.0.0.1:8081")
	keyFile := env("TG_SIGNING_KEY_FILE", "tollgate-signing-key.pem")
	health.Maybe(os.Args, health.Local(addr))
	token := os.Getenv("TG_COMPILER_TOKEN")
	if len(token) < compiler.MinTokenLength {
		log.Fatalf("set TG_COMPILER_TOKEN to a secret of at least %d characters", compiler.MinTokenLength)
	}

	key, err := loadOrCreateKey(keyFile)
	if err != nil {
		log.Fatalf("signing key: %v", err)
	}
	pub, _ := compiler.EncodePublicKey(&key.PublicKey)
	log.Printf("compiler listening on %s, key id %s\npublic key:\n%s", addr, compiler.KeyID(&key.PublicKey), pub)

	srv := &http.Server{
		Addr:              addr,
		Handler:           compiler.Handler(key, token),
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

// loadOrCreateKey reads the PEM signing key. If there is none it makes one and saves it.
//
// The new key is written to a temporary file and moved into place with a hard link, which
// fails if the file already exists. So two instances starting together cannot both win, and a
// crash cannot leave a half-written key. The loser reads the winner's key.
//
// On Windows a file mode of 0600 does not restrict who can read the file: it keeps the
// directory's permissions. Put the key in a folder only the service account can open.
// In Azure this becomes Key Vault. TODO(phase-2): key rotation with a set of trusted keys.
func loadOrCreateKey(path string) (*ecdsa.PrivateKey, error) {
	if k, err := readKey(path); err == nil {
		return k, nil
	} else if !errors.Is(err, fs.ErrNotExist) {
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
	tmp, err := os.CreateTemp(filepath.Dir(path), ".signing-key-*")
	if err != nil {
		return nil, err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(pem); err != nil {
		tmp.Close()
		return nil, err
	}
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return nil, err
	}
	if err := tmp.Close(); err != nil {
		return nil, err
	}
	if err := os.Link(tmp.Name(), path); err != nil {
		if errors.Is(err, fs.ErrExist) {
			return readKey(path) // another instance created it first
		}
		return nil, err
	}
	log.Printf("created a new signing key at %s", path)
	if runtime.GOOS == "windows" {
		log.Printf("warning: on Windows this file is not owner-only. Move it to a folder only the service account can open.")
	}
	return k, nil
}

func readKey(path string) (*ecdsa.PrivateKey, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return compiler.ParsePrivateKey(b)
}
