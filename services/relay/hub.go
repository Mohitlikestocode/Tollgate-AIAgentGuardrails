package relay

import (
	"errors"
	"sync"
)

// ErrFull means the relay is at its connection limit.
var ErrFull = errors.New("relay is full")

// Hub keeps the newest bundle of each environment and tells subscribers when it changes.
type Hub struct {
	mu       sync.RWMutex
	latest   map[string]Update
	subs     map[string]map[*Sub]struct{}
	conns    int
	maxConns int
	perKey   map[string]int
	maxKey   int
}

// NewHub makes a hub. maxConns of 0 or less means no limit.
func NewHub(maxConns int) *Hub {
	return &Hub{latest: map[string]Update{}, subs: map[string]map[*Sub]struct{}{}, maxConns: maxConns, perKey: map[string]int{}}
}

// SetMaxPerKey limits how many connections one SDK key may hold, so one key cannot use up every slot.
// 0 means no limit, which is the default: a whole fleet normally shares one key.
func (h *Hub) SetMaxPerKey(n int) {
	h.mu.Lock()
	h.maxKey = n
	h.mu.Unlock()
}

// Set stores a bundle if it is newer than the one held, and wakes the environment's subscribers.
// Versions only go up, so an old or repeated update changes nothing. It reports whether it was taken.
func (h *Hub) Set(env string, u Update) bool {
	h.mu.Lock()
	if cur, ok := h.latest[env]; ok && cur.Version >= u.Version {
		h.mu.Unlock()
		return false
	}
	h.latest[env] = u
	targets := make([]*Sub, 0, len(h.subs[env]))
	for s := range h.subs[env] {
		targets = append(targets, s)
	}
	h.mu.Unlock()

	for _, s := range targets {
		select {
		case s.notify <- struct{}{}:
		default: // already told: it will read the newest when it wakes
		}
	}
	return true
}

// Latest returns the newest bundle of an environment.
func (h *Hub) Latest(env string) (Update, bool) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	u, ok := h.latest[env]
	return u, ok
}

// Stats reports how many clients are connected and how many environments are held.
func (h *Hub) Stats() (conns, environments int) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.conns, len(h.latest)
}

// Sub is one connected client.
type Sub struct {
	h      *Hub
	env    string
	key    string
	notify chan struct{}
	once   sync.Once
}

// Subscribe registers a client for an environment.
func (h *Hub) Subscribe(env string) (*Sub, error) { return h.SubscribeKey(env, "") }

// SubscribeKey registers a client and counts it against its SDK key.
func (h *Hub) SubscribeKey(env, key string) (*Sub, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.maxConns > 0 && h.conns >= h.maxConns {
		return nil, ErrFull
	}
	if key != "" && h.maxKey > 0 && h.perKey[key] >= h.maxKey {
		return nil, ErrFull
	}
	s := &Sub{h: h, env: env, key: key, notify: make(chan struct{}, 1)}
	if key != "" {
		h.perKey[key]++
	}
	if h.subs[env] == nil {
		h.subs[env] = map[*Sub]struct{}{}
	}
	h.subs[env][s] = struct{}{}
	h.conns++
	return s, nil
}

// Wake is signalled when a newer bundle may be available. It holds at most one signal.
func (s *Sub) Wake() <-chan struct{} { return s.notify }

// Close unregisters the client. It is safe to call more than once.
func (s *Sub) Close() {
	s.once.Do(func() {
		s.h.mu.Lock()
		defer s.h.mu.Unlock()
		delete(s.h.subs[s.env], s)
		if len(s.h.subs[s.env]) == 0 {
			delete(s.h.subs, s.env)
		}
		s.h.conns--
		if s.key != "" {
			if s.h.perKey[s.key]--; s.h.perKey[s.key] <= 0 {
				delete(s.h.perKey, s.key)
			}
		}
	})
}
