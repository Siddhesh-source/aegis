package seki

import (
	"encoding/json"
	"errors"
	"sync"
	"time"
)

// Fallback decides while no node answers.
type Fallback struct {
	mode   string
	limit  int64
	window time.Duration
}

// Open lets everything through.
func Open() Fallback { return Fallback{mode: "open"} }

// Closed refuses everything.
func Closed() Fallback { return Fallback{mode: "closed"} }

// Local lets this client alone allow so much in each window, for each set of
// descriptors. It knows nothing of other clients or of what was used before.
func Local(limit int64, window time.Duration) Fallback { return Fallback{"local", limit, window} }

const (
	most  = 10_000      // sets of descriptors that Local remembers
	pause = time.Second // nobody knows when a node is back
)

type fallback struct {
	Fallback
	mu   sync.Mutex
	held map[string]*window
}

type window struct {
	ends time.Time
	used int64
}

func newFallback(f Fallback) (*fallback, error) {
	if f.mode == "" {
		return nil, errors.New("seki: choose a Fallback: Open, Closed or Local")
	}
	if f.mode == "local" && (f.limit < 1 || f.window <= 0) {
		return nil, errors.New("seki: Local needs a limit and a window")
	}
	return &fallback{Fallback: f, held: map[string]*window{}}, nil
}

func (f *fallback) decide(r Request) Decision {
	d := Decision{Allowed: f.mode == "open", Reason: NoNode, Degraded: true}
	if f.mode == "local" {
		f.local(&d, r)
	} else if !d.Allowed {
		d.RetryAfter = pause
	}
	return d
}

func (f *fallback) local(d *Decision, r Request) {
	name, _ := json.Marshal([]any{r.Namespace, r.Descriptors}) // the order of a map is fixed there
	cost, now := max(1, r.Cost), time.Now()
	f.mu.Lock()
	defer f.mu.Unlock()
	w := f.held[string(name)]
	if w == nil || !now.Before(w.ends) {
		if w == nil && len(f.held) >= most && !f.forget(now) {
			d.RetryAfter = pause // too many callers to tell them apart
			return
		}
		w = &window{ends: now.Add(f.window)}
		f.held[string(name)] = w
	}
	if d.Allowed = cost <= f.limit-w.used; d.Allowed {
		w.used += cost
	} else {
		d.RetryAfter = w.ends.Sub(now)
	}
	d.Limit, d.Remaining = f.limit, f.limit-w.used
}

// forget drops windows that are over, and reports whether there is room.
func (f *fallback) forget(now time.Time) bool {
	for name, w := range f.held {
		if !now.Before(w.ends) {
			delete(f.held, name)
		}
	}
	return len(f.held) < most
}
