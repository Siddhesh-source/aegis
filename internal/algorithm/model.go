package algorithm

import (
	"errors"
	"math"
	"slices"
)

// Model does what a script does, written to be read. It is the reference in
// tests and never decides for a server. The zero value is an empty state.
type Model struct {
	expires int64 // when Redis would forget the state
	used    bool  // there is a state

	time  int64 // buckets: when parts was right. GCRA: the theoretical arrival time
	parts int64 // token bucket: what is left. Leaky bucket: the level
	unit  int64 // parts of one token

	window, count int64 // fixed window: its start and what it holds

	log []request // sliding log and counter, oldest first
}

type request struct{ at, cost int64 }

// Take decides at a given time.
func (m *Model) Take(l Limit, cost, now int64) (Decision, error) {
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
		d = next.fixedWindow(l, cost, now)
	case TokenBucket:
		d = next.tokenBucket(l, cost, now)
	case SlidingCounter:
		d = next.slidingCounter(l, cost, now)
	case SlidingLog:
		d = next.slidingLog(l, cost, now)
	case LeakyBucket:
		d = next.leakyBucket(l, cost, now)
	case GCRA:
		d = next.gcra(l, cost, now)
	}
	d.Remaining = max(0, d.Remaining)
	if d.Allowed { // a refusal changes nothing
		d.Retry = 0
		next.used = true
		next.expires = now + ceilDiv(d.Reset, 1000)*1000 + 1_000_000
		*m = next
	}
	return d, nil
}

func (m *Model) clone() Model {
	c := *m
	c.log = slices.Clone(m.log)
	return c
}

func (m *Model) fixedWindow(l Limit, cost, real int64) Decision {
	now := max(real, m.window)
	var start, end int64
	if l.Calendar != "" {
		e := l.edges(now)
		start, end = e[1], e[2]
	} else {
		start = floorDiv(now-l.Offset, l.Period)*l.Period + l.Offset
		end = start + l.Period
	}
	if start != m.window {
		m.window, m.count = start, 0
	}
	d := Decision{At: now, Retry: end - real}
	if m.count+cost <= l.Count {
		d.Allowed = true
		m.count += cost
	}
	if m.count > 0 {
		d.Reset = end - real
	}
	d.Remaining = l.Count - m.count
	return d
}

func (m *Model) tokenBucket(l Limit, cost, real int64) Decision {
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
		m.parts -= cost * unit
	} else {
		d.Retry = ceilDiv(missing, gain) + now - real
	}
	if m.parts < full {
		d.Reset = ceilDiv(full-m.parts, gain) + now - real
	}
	d.Remaining = m.parts / unit
	return d
}

func (m *Model) leakyBucket(l Limit, cost, real int64) Decision {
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
		m.parts += cost * unit
	} else {
		d.Retry = ceilDiv(over, leak) + now - real
	}
	if m.parts > 0 {
		d.Reset = ceilDiv(m.parts, leak) + now - real
	}
	d.Remaining = (full - m.parts) / unit
	return d
}

func (m *Model) gcra(l Limit, cost, now int64) Decision {
	interval := l.interval()
	tolerance := interval * l.Burst
	m.time = max(m.time, now)
	d := Decision{At: now}
	if wait := m.time + interval*cost - tolerance - now; wait <= 0 {
		d.Allowed = true
		m.time += interval * cost
	} else {
		d.Retry = wait
	}
	d.Remaining = floorDiv(tolerance-(m.time-now), interval)
	d.Reset = m.time - now
	return d
}

// slidingCounter keeps one entry for each slot. Its time is the last
// microsecond of the slot, as if everything in it had come that late.
func (m *Model) slidingCounter(l Limit, cost, real int64) Decision {
	slot := l.slot()
	now := real
	if len(m.log) > 0 {
		now = max(now, m.log[len(m.log)-1].at-slot+1) // the start of the newest slot
	}
	d := m.rolling(l, cost, real, now, floorDiv(now, slot)*slot+slot-1)
	if n := len(m.log); n > 1 && m.log[n-1].at == m.log[n-2].at {
		m.log[n-2].cost += m.log[n-1].cost
		m.log = m.log[:n-1]
	}
	return d
}

func (m *Model) slidingLog(l Limit, cost, real int64) Decision {
	now := real
	if len(m.log) > 0 {
		now = max(now, m.log[len(m.log)-1].at)
	}
	return m.rolling(l, cost, real, now, now)
}

// rolling allows what fits into the window that ends now, and writes it down
// under the time at.
func (m *Model) rolling(l Limit, cost, real, now, at int64) Decision {
	m.log = slices.DeleteFunc(m.log, func(r request) bool { return r.at <= now-l.Period })
	var used int64
	for _, r := range m.log {
		used += r.cost
	}
	d := Decision{At: now}
	if used+cost <= l.Count {
		d.Allowed = true
		used += cost
		m.log = append(m.log, request{at, cost})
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
	if len(m.log) > 0 {
		d.Reset = m.log[len(m.log)-1].at + l.Period - real
	}
	return d
}

func floorDiv(a, b int64) int64 {
	if a < 0 {
		return -ceilDiv(-a, b)
	}
	return a / b
}
