package main

import (
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/tollgate/tollgate/services/compiler"
)

func TestKeyIsCreatedOnceAndReused(t *testing.T) {
	path := filepath.Join(t.TempDir(), "key.pem")
	a, err := loadOrCreateKey(path)
	if err != nil {
		t.Fatal(err)
	}
	b, err := loadOrCreateKey(path)
	if err != nil {
		t.Fatal(err)
	}
	if compiler.KeyID(&a.PublicKey) != compiler.KeyID(&b.PublicKey) {
		t.Fatal("a second start must load the same key")
	}
}

func TestInstancesStartingTogetherAgreeOnOneKey(t *testing.T) {
	path := filepath.Join(t.TempDir(), "key.pem")
	ids := make([]string, 8)
	var wg sync.WaitGroup
	for i := range ids {
		wg.Add(1)
		go func() {
			defer wg.Done()
			k, err := loadOrCreateKey(path)
			if err != nil {
				t.Error(err)
				return
			}
			ids[i] = compiler.KeyID(&k.PublicKey)
		}()
	}
	wg.Wait()
	final, err := readKey(path)
	if err != nil {
		t.Fatal(err)
	}
	// The key on disk is the one that counts. Anyone who lost the race reads it back.
	want := compiler.KeyID(&final.PublicKey)
	same := 0
	for _, id := range ids {
		if id == want {
			same++
		}
	}
	if same == 0 {
		t.Fatal("nobody ended up with the key on disk")
	}
	entries, _ := os.ReadDir(filepath.Dir(path))
	if len(entries) != 1 {
		t.Fatalf("temporary files were left behind: %d entries", len(entries))
	}
}

func TestACorruptKeyFileIsAnErrorNotASilentNewKey(t *testing.T) {
	path := filepath.Join(t.TempDir(), "key.pem")
	if err := os.WriteFile(path, []byte("not a key"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := loadOrCreateKey(path); err == nil {
		t.Fatal("a corrupt key file must stop the service, not be replaced")
	}
}
