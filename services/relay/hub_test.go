package relay

import "testing"

func up(v uint64) Update { return Update{Version: v, Hash: "h", Signature: "s", Bundle: []byte("b")} }

func TestHubOnlyMovesForward(t *testing.T) {
	h := NewHub(0)
	if !h.Set("e", up(2)) {
		t.Fatal("first update must be taken")
	}
	if h.Set("e", up(2)) || h.Set("e", up(1)) {
		t.Fatal("a repeated or older version must be ignored")
	}
	if !h.Set("e", up(3)) {
		t.Fatal("a newer version must be taken")
	}
	if u, _ := h.Latest("e"); u.Version != 3 {
		t.Fatalf("latest is %d, want 3", u.Version)
	}
	if _, ok := h.Latest("other"); ok {
		t.Fatal("an environment with no bundle has no latest")
	}
}

func TestHubWakesOnlyThatEnvironmentAndKeepsOneSignal(t *testing.T) {
	h := NewHub(0)
	a, _ := h.Subscribe("a")
	b, _ := h.Subscribe("b")
	defer a.Close()
	defer b.Close()

	// Many updates while nobody is listening leave exactly one wake-up, so a slow client skips to the newest.
	for v := uint64(1); v <= 50; v++ {
		h.Set("a", up(v))
	}
	select {
	case <-a.Wake():
	default:
		t.Fatal("subscriber of a must be woken")
	}
	select {
	case <-a.Wake():
		t.Fatal("there must be only one pending wake-up")
	default:
	}
	select {
	case <-b.Wake():
		t.Fatal("subscriber of b must not be woken by a")
	default:
	}
}

func TestHubConnectionLimitAndCleanup(t *testing.T) {
	h := NewHub(2)
	s1, err1 := h.Subscribe("e")
	s2, err2 := h.Subscribe("e")
	if err1 != nil || err2 != nil {
		t.Fatal("two connections must fit")
	}
	if _, err := h.Subscribe("e"); err != ErrFull {
		t.Fatalf("the third must be refused, got %v", err)
	}
	s1.Close()
	s1.Close() // closing twice must not free a slot twice
	if c, _ := h.Stats(); c != 1 {
		t.Fatalf("want 1 connection, got %d", c)
	}
	s3, err := h.Subscribe("e")
	if err != nil {
		t.Fatalf("a freed slot must be usable: %v", err)
	}
	s2.Close()
	s3.Close()
	if c, _ := h.Stats(); c != 0 {
		t.Fatalf("want 0 connections, got %d", c)
	}
	if len(h.subs) != 0 {
		t.Fatal("empty environments must be cleaned up")
	}
}
