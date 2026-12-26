package algorithm

import (
	"errors"
	"math"
	"slices"
)

// Model does what a script does, written to be read. It is the reference in
// tests, and counts in a node while its backend is away. The zero value is an
// empty state.
type Model struct {
	expires int64 // when Redis would forget the state
	used    bool  // there is a state

	time  int64 // buckets, sliding counter: the latest time. GCRA: the theoretical arrival time
	parts int64 // token bucket: what is left. Leaky bucket: the level
	unit  int64 // parts of one token

	window, count int64 // fixed window: its start and what it holds

	log []request // sliding log and counter, oldest first
}

type request struct{ at, cost int64 }

// Take decides at a given time, and counts what it allows.
func (m *Model) Take(l Limit, cost, now int64) (Decision, error) { return m.decide(l, cost, now, true) }

// Look decides without counting.
func (m *Model) Look(l Limit, cost, now int64) (Decision, error) {
	return m.decide(l, cost, now, false)
}

func (m *Model) decide(l Limit, cost, now int64, counts bool) (Decision, error) {
	if err := errors.Join(l.Validate(), l.validateCost(cost)); err != nil {
		return Decision{}, err
	}
	if m.used && now >= m.expires {
		*m = Model{}
	}
	next := m.clone()
	var d Decision
	switch l.Kind {
	case FixedWindow:
		d = next.fixedWindow(l, cost, now, counts)
	case TokenBucket:
		d = next.tokenBucket(l, cost, now, counts)
	case SlidingCounter:
		d = next.slidingCounter(l, cost, now, counts)
	case SlidingLog:
		d = next.slidingLog(l, cost, now, counts)
	case LeakyBucket:
		d = next.leakyBucket(l, cost, now, counts)
	case GCRA:
		d = next.gcra(l, cost, now, counts)
	}
	d.Remaining = max(0, d.Remaining)
	if d.Allowed {
		d.Retry = 0
	}
	if d.Allowed && counts { // a refusal changes nothing
		next.used = true
		next.expires = now + ceilDiv(d.Reset, 1000)*1000 + 1_000_000
		*m = next
	}
	return d, nil
}

// Expired reports whether the state no longer matters.
func (m *Model) Expired(now int64) bool { return !m.used || now >= m.expires }

func (m *Model) clone() Model {
	c := *m
	c.log = slices.Clone(m.log)
	return c
}

func (l Limit) window(at int64) (start, end int64) {
	if l.Calendar != "" {
		e := l.edges(at)
		return e[1], e[2]
	}
	start = floorDiv(at-l.Offset, l.Period)*l.Period + l.Offset
	return start, start + l.Period
}

func (m *Model) fixedWindow(l Limit, cost, real int64, counts bool) Decision {
	now := max(real, m.window)
	start, end := l.window(now)
	if start != m.window {
		m.window, m.count = start, 0
	}
	d := Decision{At: now, Retry: end - real}
	if m.count+cost <= l.Count {
		d.Allowed = true
		if counts {
			m.count += cost
		}
	}
	if m.count > 0 {
		d.Reset = end - real
	}
	d.Remaining = l.Count - m.count
	return d
}

func (m *Model) tokenBucket(l Limit, cost, real int64, counts bool) Decision {
	gain, unit := l.parts()
	full := l.Burst * unit
	if !m.used {
		m.parts, m.time, m.unit = full, real, unit
	}
	if m.unit != unit {
		count := m.parts / m.unit
		rest := float64(m.parts%m.unit) / float64(m.unit) * float64(unit)
		if count >= l.Burst {
			m.parts = full
		} else {
			m.parts = count*unit + max(0, int64(math.Floor(rest))-1)
		}
		m.unit = unit
	}
	m.parts = min(m.parts, full)
	now := max(real, m.time)
	if passed := now - m.time; passed >= ceilDiv(full-m.parts, gain) {
		m.parts = full
	} else {
		m.parts += passed * gain
	}
	m.time = now

	d := Decision{At: now}
	if missing := cost*unit - m.parts; missing <= 0 {
		d.Allowed = true
		if counts {
			m.parts -= cost * unit
		}
	} else {
		d.Retry = ceilDiv(missing, gain) + now - real
	}
	if m.parts < full {
		d.Reset = ceilDiv(full-m.parts, gain) + now - real
	}
	d.Remaining = m.parts / unit
	return d
}

func (m *Model) leakyBucket(l Limit, cost, real int64, counts bool) Decision {
	leak, unit := l.parts()
	full := l.Burst * unit
	if !m.used {
		m.time, m.unit = real, unit
	}
	if m.unit != unit {
		count := m.parts / m.unit
		rest := float64(m.parts%m.unit) / float64(m.unit) * float64(unit)
		if count >= l.Burst {
			m.parts = full
		} else {
			m.parts = count*unit + int64(math.Ceil(rest)) + 1
		}
		m.unit = unit
	}
	m.parts = min(m.parts, full)
	now := max(real, m.time)
	if passed := now - m.time; passed >= ceilDiv(m.parts, leak) {
		m.parts = 0
	} else {
		m.parts -= passed * leak
	}
	m.time = now

	d := Decision{At: now}
	if over := m.parts + cost*unit - full; over <= 0 {
		d.Allowed = true
		if counts {
			m.parts += cost * unit
		}
	} else {
		d.Retry = ceilDiv(over, leak) + now - real
	}
	if m.parts > 0 {
		d.Reset = ceilDiv(m.parts, leak) + now - real
	}
	d.Remaining = (full - m.parts) / unit
	return d
}

func (m *Model) gcra(l Limit, cost, now int64, counts bool) Decision {
	interval := l.interval()
	tolerance := interval * l.Burst
	m.time = max(m.time, now)
	d := Decision{At: now}
	if wait := m.time + interval*cost - tolerance - now; wait <= 0 {
		d.Allowed = true
		if counts {
			m.time += interval * cost
		}
	} else {
		d.Retry = wait
	}
	d.Remaining = floorDiv(tolerance-(m.time-now), interval)
	d.Reset = m.time - now
	return d
}

// slidingCounter keeps one entry for each slot. Its time is the last
// microsecond of the slot, as if everything in it had come that late.
func (m *Model) slidingCounter(l Limit, cost, real int64, counts bool) Decision {
	slot := l.slot()
	now := max(real, m.time)
	m.time = now
	d := m.rolling(l, cost, real, now, floorDiv(now, slot)*slot+slot-1, counts)
	if n := len(m.log); n > 1 && m.log[n-1].at == m.log[n-2].at {
		m.log[n-2].cost += m.log[n-1].cost
		m.log = m.log[:n-1]
	}
	return d
}

func (m *Model) slidingLog(l Limit, cost, real int64, counts bool) Decision {
	now := real
	if len(m.log) > 0 {
		now = max(now, m.log[len(m.log)-1].at)
	}
	return m.rolling(l, cost, real, now, now, counts)
}

// rolling allows what fits into the window that ends now, and writes it down
// under the time at.
func (m *Model) rolling(l Limit, cost, real, now, at int64, counts bool) Decision {
	m.log = slices.DeleteFunc(m.log, func(r request) bool { return r.at <= now-l.Period })
	var used int64
	for _, r := range m.log {
		used += r.cost
	}
	d := Decision{At: now}
	if used+cost <= l.Count {
		d.Allowed = true
		if counts {
			used += cost
			m.log = append(m.log, request{at, cost})
		}
	} else {
		left := used
		for _, r := range m.log {
			if left -= r.cost; left+cost <= l.Count {
				d.Retry = r.at + l.Period - real
				break
			}
		}
	}
	d.Remaining = l.Count - used
	if used > 0 {
		d.Reset = m.log[len(m.log)-1].at + l.Period - real
	}
	return d
}

// Give takes back what was counted at a time. Only what time has not returned
// already comes back: see docs/ALGORITHMS.md §8.
func (m *Model) Give(l Limit, cost, at, now int64) {
	if m.used && now >= m.expires {
		*m = Model{}
	}
	if !m.used {
		return
	}
	switch l.Kind {
	case FixedWindow:
		if start, _ := l.window(at); m.window == start {
			m.count = max(0, m.count-cost)
		}
	case TokenBucket, LeakyBucket:
		gain, unit := l.parts()
		if m.unit != unit || m.time < at { // a new state after the clock went back
			return
		}
		back := int64(0)
		if passed := max(now, m.time) - at; passed < ceilDiv(cost*unit, gain) {
			back = max(0, cost*unit-passed*gain)
		}
		if l.Kind == TokenBucket {
			m.parts = min(l.Burst*unit, m.parts+back)
		} else {
			m.parts = max(0, m.parts-back)
		}
	case GCRA:
		if now >= at {
			m.time -= max(0, l.interval()*cost-(now-at))
		}
	case SlidingLog:
		first := slices.IndexFunc(m.log, func(r request) bool { return r.at >= at })
		i := slices.Index(m.log, request{at, cost})
		switch {
		case i < 0 || len(m.log)-first > 100:
		case i == len(m.log)-1 && i == first: // the latest time stays known
			m.log[i].cost = 0
		default:
			m.log = slices.Delete(m.log, i, i+1)
		}
	case SlidingCounter:
		slot := l.slot()
		if m.time < at {
			return
		}
		for i := range m.log {
			if m.log[i].at == floorDiv(at, slot)*slot+slot-1 {
				m.log[i].cost = max(0, m.log[i].cost-cost)
			}
		}
		m.log = slices.DeleteFunc(m.log, func(r request) bool { return r.cost == 0 })
	}
}

func floorDiv(a, b int64) int64 {
	if a < 0 {
		return -ceilDiv(-a, b)
	}
	return a / b
}
