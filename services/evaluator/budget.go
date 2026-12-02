package evaluator

import (
	"sync"
	"time"

	"github.com/tollgate/tollgate/services/compiler"
)

// Budgets counts calls and spend per agent, in memory. Calls are counted in fixed one minute windows
// and spend per UTC day. TODO(phase-3): share counters across gateways in Scale mode.
type Budgets struct {
	mu    sync.Mutex
	now   func() time.Time
	calls map[string]*window
	spend map[string]*day
	ops   int
}

type window struct {
	start time.Time
	n     int
}

type day struct {
	date  string
	total float64
}

// NewBudgets makes empty counters. clock may be nil.
func NewBudgets(clock func() time.Time) *Budgets {
	if clock == nil {
		clock = time.Now
	}
	return &Budgets{now: clock, calls: map[string]*window{}, spend: map[string]*day{}}
}

// Allow records one call and says whether it fits the budget. A call that does not fit is not counted,
// so a blocked agent does not push its own count further over.
func (b *Budgets) Allow(rule, agent string, lim compiler.Budget, cost float64) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	now := b.now().UTC()
	key := rule + "|" + agent

	b.ops++
	if b.ops%1000 == 0 {
		b.prune(now)
	}

	var w *window
	if lim.MaxCallsPerMinute > 0 {
		w = b.calls[key]
		if w == nil || now.Sub(w.start) >= time.Minute {
			w = &window{start: now.Truncate(time.Minute)}
			b.calls[key] = w
		}
		if w.n+1 > lim.MaxCallsPerMinute {
			return false
		}
	}
	var d *day
	if lim.MaxSpendPerDay > 0 {
		date := now.Format("2006-01-02")
		d = b.spend[key]
		if d == nil || d.date != date {
			d = &day{date: date}
			b.spend[key] = d
		}
		if d.total+cost > lim.MaxSpendPerDay {
			return false
		}
	}
	if w != nil {
		w.n++
	}
	if d != nil {
		d.total += cost
	}
	return true
}

// prune forgets counters that are old, so memory does not grow with every agent ever seen.
func (b *Budgets) prune(now time.Time) {
	for k, w := range b.calls {
		if now.Sub(w.start) > 2*time.Minute {
			delete(b.calls, k)
		}
	}
	today := now.Format("2006-01-02")
	for k, d := range b.spend {
		if d.date != today {
			delete(b.spend, k)
		}
	}
}
