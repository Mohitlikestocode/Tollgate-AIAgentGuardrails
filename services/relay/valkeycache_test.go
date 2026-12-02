package relay

import (
	"context"
	"os"
	"sync/atomic"
	"testing"
	"time"
)

type countingStore struct {
	calls atomic.Int32
	ok    bool
}

func (c *countingStore) Authenticate(_ context.Context, secret string) (Principal, error) {
	c.calls.Add(1)
	if !c.ok {
		return Principal{}, ErrUnauthorized
	}
	return Principal{TenantID: "t-1", EnvironmentID: "e-1", KeyID: "k-1"}, nil
}

func TestValkeyCacheShortCircuitsTheDatabaseAndSharesBetweenRelays(t *testing.T) {
	addr := os.Getenv("TG_TEST_VALKEY")
	if addr == "" {
		t.Skip("set TG_TEST_VALKEY, for example 127.0.0.1:16379")
	}
	secret := "tg_live_" + time.Now().Format("150405.000000000")
	db := &countingStore{ok: true}
	a, err := NewValkeyAuthCache(db, addr, "", 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	b, err := NewValkeyAuthCache(db, addr, "", 2*time.Second) // a second relay replica
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	for i, s := range []Store{a, b, a, b} {
		p, err := s.Authenticate(context.Background(), secret)
		if err != nil || p.KeyID != "k-1" {
			t.Fatalf("lookup %d: %+v %v", i, p, err)
		}
	}
	if n := db.calls.Load(); n != 1 {
		t.Fatalf("four lookups across two relays must reach the database once, got %d", n)
	}
	time.Sleep(2200 * time.Millisecond)
	if _, err := a.Authenticate(context.Background(), secret); err != nil || db.calls.Load() != 2 {
		t.Fatalf("after the TTL the database is asked again: calls=%d err=%v", db.calls.Load(), err)
	}
}

func TestValkeyCacheNeverSharesARefusedKey(t *testing.T) {
	addr := os.Getenv("TG_TEST_VALKEY")
	if addr == "" {
		t.Skip("set TG_TEST_VALKEY")
	}
	db := &countingStore{}
	c, err := NewValkeyAuthCache(db, addr, "", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	for i := 0; i < 3; i++ {
		if _, err := c.Authenticate(context.Background(), "tg_live_bad"+time.Now().Format("150405.000000")); err != ErrUnauthorized {
			t.Fatalf("%v", err)
		}
	}
}

func TestValkeyCacheFallsBackToTheDatabaseWhenValkeyIsGone(t *testing.T) {
	addr := os.Getenv("TG_TEST_VALKEY")
	if addr == "" {
		t.Skip("set TG_TEST_VALKEY")
	}
	db := &countingStore{ok: true}
	c, err := NewValkeyAuthCache(db, addr, "", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	c.Close() // every call to Valkey now fails
	start := time.Now()
	p, err := c.Authenticate(context.Background(), "tg_live_x")
	if err != nil || p.KeyID != "k-1" || db.calls.Load() != 1 {
		t.Fatalf("%+v %v calls=%d", p, err, db.calls.Load())
	}
	if time.Since(start) > 3*time.Second {
		t.Fatalf("a failing cache must not slow lookups: %v", time.Since(start))
	}
}

func TestValkeyCacheRefusesToStartWithoutAServer(t *testing.T) {
	if _, err := NewValkeyAuthCache(&countingStore{}, "127.0.0.1:1", "", time.Minute); err == nil {
		t.Fatal("expected an error")
	}
}
