package resilience

import (
	"sync"
	"time"

	"github.com/Siddhesh-source/seki/internal/algorithm"
)

// Local counts in the memory of this node while a backend is away. It starts
// empty and knows nothing of what the backend has counted: it bounds what gets
// through, and is not the limit of the policy.
type Local struct {
	mu     sync.Mutex
	most   int
	states map[string]*algorithm.Model
	start  time.Time
}

// NewLocal returns a counter for at most this many keys.
func NewLocal(most int) *Local {
	return &Local{most: most, states: map[string]*algorithm.Model{}, start: time.Now()}
}

// Decide counts on all limits or on none, like a backend. With counts false it
// only looks.
func (l *Local) Decide(limits []algorithm.Count, cost int64, counts bool) (all []algorithm.Decision, allowed bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.start.Add(time.Since(l.start)).UnixMicro() // setting the clock changes nothing
	all, allowed = make([]algorithm.Decision, len(limits)), true
	fresh := 0
	for i, c := range limits {
		m := l.states[name(c)]
		if m == nil {
			m = &algorithm.Model{}
			fresh++
		}
		d, err := m.Look(c.Limit, cost, now)
		if err != nil {
			d = algorithm.Decision{} // more than this node may ever give out
		}
		all[i] = d
		allowed = allowed && d.Allowed
	}
	if !allowed || !counts {
		return all, allowed
	}
	if !l.room(fresh, now) {
		for i := range all {
			all[i] = algorithm.Decision{}
		}
		return all, false
	}
	for i, c := range limits {
		m := l.states[name(c)]
		if m == nil {
			m = &algorithm.Model{}
			l.states[name(c)] = m
		}
		all[i], _ = m.Take(c.Limit, cost, now) // Look has checked it
	}
	return all, true
}

func name(c algorithm.Count) string { return c.Key + ":" + c.Limit.Tag() }

// room forgets some states that no longer matter, and reports whether so many
// new ones fit. A state that matters is never dropped to make room.
func (l *Local) room(fresh int, now int64) bool {
	if fresh == 0 {
		return true
	}
	looked := 0
	for k, m := range l.states { // starts at a random place
		if m.Expired(now) {
			delete(l.states, k)
		}
		if looked++; looked == 20 {
			break
		}
	}
	return len(l.states)+fresh <= l.most
}
