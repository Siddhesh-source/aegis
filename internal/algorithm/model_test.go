package algorithm

import (
	"errors"
	"math"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Siddhesh-source/seki/internal/bound"
)

const second = int64(1e6)

// The table in docs/ALGORITHMS.md §7.
func TestGCRAExample(t *testing.T) {
	l := Limit{Kind: GCRA, Count: 1, Period: second, Burst: 3}
	var m Model
	for i, c := range []struct {
		at               int64
		allowed          bool
		remaining, retry int64
	}{{0, true, 2, 0}, {0, true, 1, 0}, {0, true, 0, 0}, {second / 2, false, 0, second / 2}, {second, true, 0, 0}} {
		d := take(t, &m, l, 1, c.at)
		if d.Allowed != c.allowed || d.Remaining != c.remaining || d.Retry != c.retry {
			t.Errorf("request %d: %+v, want %+v", i+1, d, c)
		}
	}
}

// Every algorithm keeps its bound, tells the exact time to wait, and may
// forget its state when it says so. The clock also jumps, in both directions.
func TestInvariants(t *testing.T) {
	t.Parallel()
	seed := rand.Uint64()
	t.Logf("seed %d", seed)
	for _, kind := range Kinds {
		r := rand.New(rand.NewPCG(seed, 2))
		allowed, refused := 0, 0
		for range 4000 {
			l := Limit{Kind: kind, Count: 1 + r.Int64N(20)}
			l.Period = l.Count * (MinPeriod + r.Int64N(5000)) // a whole interval
			var promise bound.Bound
			switch kind {
			case FixedWindow:
				l.Offset = r.Int64N(l.Period)
				promise = bound.Aligned{Limit: l.Count, Window: l.Period, Offset: l.Offset}
			case SlidingLog, SlidingCounter:
				promise = bound.Rolling{Limit: l.Count, Window: l.Period}
			default:
				l.Burst = 1 + r.Int64N(20)
				promise = bound.Rate{Burst: l.Burst, Interval: l.Period / l.Count}
			}
			var m, keeper Model
			var admitted []bound.Admission
			now := 1e15 + r.Int64N(1e9)
			for range 100 {
				switch r.IntN(12) {
				case 0:
					now -= r.Int64N(2 * l.Period)
				case 1:
					now += r.Int64N(3*l.Period) + second
				default:
					now += r.Int64N(2 * l.Period / l.Count)
				}
				cost := 1 + r.Int64N(1+l.Capacity()/3)
				before := m.clone()
				d := take(t, &m, l, cost, now)

				keeper.expires = 1 << 62
				if k := take(t, &keeper, l, cost, now); k != d {
					t.Fatalf("%+v: the state expired too early: %+v, without expiry %+v", l, d, k)
				}
				if d.Allowed {
					allowed++
					admitted = append(admitted, bound.Admission{At: d.At, Cost: cost})
					continue
				}
				refused++
				early, late := before.clone(), before.clone()
				if d.Retry <= 0 || take(t, &early, l, cost, now+d.Retry-1).Allowed || !take(t, &late, l, cost, now+d.Retry).Allowed {
					t.Fatalf("%+v cost %d at %d: the time to wait is not exact: %+v", l, cost, now, d)
				}
			}
			if v, found, err := bound.Check(admitted, promise); found || err != nil {
				t.Fatalf("%+v: %v %v", l, v, err)
			}
		}
		if allowed < 1000 || refused < 1000 {
			t.Errorf("%s: %d allowed and %d refused prove little", kind, allowed, refused)
		}
	}
}

// More quota at once after a change would be a way to gain some.
func TestNewNumbersGiveNothing(t *testing.T) {
	for _, kind := range []Kind{TokenBucket, LeakyBucket, GCRA} {
		var m Model
		old := Limit{Kind: kind, Count: 3, Period: 7 * second, Burst: 10}
		take(t, &m, old, 10, 1e15)
		for _, l := range []Limit{{Kind: kind, Count: 7, Period: 3 * second, Burst: 10}, {Kind: kind, Count: 1, Period: second, Burst: 5}} {
			next := m.clone()
			if d := take(t, &next, l, 1, 1e15); d.Allowed {
				t.Errorf("%s: an empty limit allowed a request after a change to %+v", kind, l)
			}
		}
	}
	for _, kind := range []Kind{FixedWindow, SlidingCounter, SlidingLog} {
		var m Model
		l := Limit{Kind: kind, Count: 5, Period: second}
		take(t, &m, l, 5, 1e15)
		l.Count = 7
		if d := take(t, &m, l, 1, 1e15); !d.Allowed || d.Remaining != 1 {
			t.Errorf("%s: raised from 5 to 7 after 5 requests: %+v", kind, d)
		}
	}
}

func TestLimitsOfNumbers(t *testing.T) {
	day := int64(24 * 3600 * 1e6)
	const prime = MaxCount - 87 // shares no factor with a day, so a token has the most parts
	for name, c := range map[string]struct{ good, bad Limit }{
		"count":            {Limit{Kind: FixedWindow, Count: 1, Period: second}, Limit{Kind: FixedWindow, Period: second}},
		"largest count":    {Limit{Kind: FixedWindow, Count: MaxCount, Period: second}, Limit{Kind: FixedWindow, Count: MaxCount + 1, Period: second}},
		"shortest period":  {Limit{Kind: FixedWindow, Count: 1, Period: MinPeriod}, Limit{Kind: FixedWindow, Count: 1, Period: MinPeriod - 1}},
		"longest period":   {Limit{Kind: FixedWindow, Count: 1, Period: MaxPeriod}, Limit{Kind: FixedWindow, Count: 1, Period: MaxPeriod + 1}},
		"offset":           {Limit{Kind: FixedWindow, Count: 1, Period: second, Offset: second - 1}, Limit{Kind: FixedWindow, Count: 1, Period: second, Offset: second}},
		"log":              {Limit{Kind: SlidingLog, Count: MaxLog, Period: day}, Limit{Kind: SlidingLog, Count: MaxLog + 1, Period: day}},
		"sliding counter":  {Limit{Kind: SlidingCounter, Count: MaxCount, Period: MaxPeriod}, Limit{Kind: SlidingCounter, Count: MaxCount + 1, Period: MaxPeriod}},
		"token bucket":     {Limit{Kind: TokenBucket, Count: 1, Period: MinPeriod, Burst: MaxCount}, Limit{Kind: TokenBucket, Count: 1, Period: MinPeriod, Burst: MaxCount + 1}},
		"bucket in parts":  {Limit{Kind: LeakyBucket, Count: prime, Period: day, Burst: (MaxExact - prime) / day}, Limit{Kind: LeakyBucket, Count: prime, Period: day, Burst: (MaxExact-prime)/day + 1}},
		"gcra tolerance":   {Limit{Kind: GCRA, Count: 1, Period: day, Burst: maxRefill / day}, Limit{Kind: GCRA, Count: 1, Period: day, Burst: maxRefill/day + 1}},
		"gcra rounding":    {Limit{Kind: GCRA, Count: 1e6, Period: second, Burst: 1}, Limit{Kind: GCRA, Count: 600_000, Period: second, Burst: 1}},
		"burst missing":    {Limit{Kind: GCRA, Count: 1, Period: second, Burst: 1}, Limit{Kind: GCRA, Count: 1, Period: second}},
		"burst not wanted": {Limit{Kind: SlidingLog, Count: 1, Period: second}, Limit{Kind: SlidingLog, Count: 1, Period: second, Burst: 1}},
		"calendar":         {Limit{Kind: FixedWindow, Count: 1, Calendar: Day, Zone: time.UTC}, Limit{Kind: FixedWindow, Count: 1, Calendar: Day}},
		"algorithm":        {Limit{Kind: GCRA, Count: 1, Period: second, Burst: 1}, Limit{Kind: "other", Count: 1, Period: second}},
	} {
		if err := c.good.Validate(); err != nil {
			t.Errorf("%s: %+v: %v", name, c.good, err)
		}
		if err := c.bad.Validate(); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: %+v: got %v", name, c.bad, err)
		}
		var m Model
		for _, cost := range []int64{-1, 0, c.good.Capacity() + 1} {
			if _, err := m.Take(c.good, cost, 1e15); !errors.Is(err, ErrInvalid) {
				t.Errorf("%s: cost %d: got %v", name, cost, err)
			}
		}
		// The largest cost works on an empty state, and then nothing is left.
		if d := take(t, &m, c.good, c.good.Capacity(), 1e15); !d.Allowed || d.Remaining != 0 {
			t.Errorf("%s: %+v at full cost: %+v", name, c.good, d)
		}
	}
}

// A day has 23 or 25 hours when clocks change for summer.
func TestCalendarFollowsTheZone(t *testing.T) {
	zone, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		calendar Calendar
		at       time.Time
		hours    int64
	}{
		{Day, time.Date(2026, 3, 29, 0, 0, 0, 0, zone), 23},
		{Day, time.Date(2026, 10, 25, 0, 0, 0, 0, zone), 25},
		{Day, time.Date(2026, 6, 1, 0, 0, 0, 0, zone), 24},
		{Month, time.Date(2028, 2, 1, 0, 0, 0, 0, zone), 29 * 24},
		{Month, time.Date(2026, 12, 1, 0, 0, 0, 0, zone), 31 * 24},
	} {
		var m Model
		l := Limit{Kind: FixedWindow, Count: 1, Calendar: c.calendar, Zone: zone}
		if d := take(t, &m, l, 1, c.at.UnixMicro()); d.Reset != c.hours*3600*second {
			t.Errorf("%s from %s lasts %d hours, want %d", c.calendar, c.at, d.Reset/3600/second, c.hours)
		}
	}
}

// Everything at the end of one window, then as much as possible in the next.
// This got almost twice the limit through a counter that estimates.
func TestSlidingCounterCannotBeGamed(t *testing.T) {
	l := Limit{Kind: SlidingCounter, Count: 100, Period: 60 * second}
	for _, early := range []int64{1, second, l.slot() - 1, l.slot(), l.slot() + 1, 30 * second} {
		var m Model
		start := 1_000_000 * l.Period
		var admitted []int64
		for range 200 {
			if take(t, &m, l, 1, start-early).Allowed {
				admitted = append(admitted, start-early)
			}
		}
		for at := start; at < start+3*l.Period; at += second / 20 {
			if take(t, &m, l, 1, at).Allowed {
				admitted = append(admitted, at)
			}
		}
		if worst := mostInAnyWindow(admitted, l.Period); worst != 100 {
			t.Errorf("%d in one minute after a burst %dµs before its start, want 100", worst, early)
		}
	}
}

// A slot is dropped, and then the clock goes back to a moment when it would
// still count, within the same newest slot.
func TestSlidingCounterRemembersTheLatestMoment(t *testing.T) {
	l := Limit{Kind: SlidingCounter, Count: 2, Period: 32_000} // slots of 1000
	var m Model
	var admitted []bound.Admission
	for _, at := range []int64{500, 500, 32_999, 32_100} {
		if d := take(t, &m, l, 1, 1e15+at); d.Allowed {
			admitted = append(admitted, bound.Admission{At: d.At, Cost: 1})
		}
	}
	if v, found, err := bound.Check(admitted, bound.Rolling{Limit: 2, Window: l.Period}); found || err != nil {
		t.Errorf("%v %v", v, err)
	}
}

// The price: it refuses only what a log over one slot more would refuse too.
func TestSlidingCounterIsNotTooStrict(t *testing.T) {
	t.Parallel()
	seed := rand.Uint64()
	t.Logf("seed %d", seed)
	r := rand.New(rand.NewPCG(seed, 4))
	refused := 0
	for range 300 {
		l := Limit{Kind: SlidingCounter, Count: 1 + r.Int64N(50), Period: MinPeriod + r.Int64N(1e6)}
		var m Model
		var log []request
		now := int64(1e15)
		for range 300 {
			now += r.Int64N(3 * l.Period / l.Count)
			cost := 1 + r.Int64N(1+l.Count/4)
			if take(t, &m, l, cost, now).Allowed {
				log = append(log, request{now, cost})
				continue
			}
			refused++
			sum := cost
			for _, q := range log {
				if q.at > now-l.Period-l.slot() {
					sum += q.cost
				}
			}
			if sum <= l.Count {
				t.Fatalf("%+v cost %d at %d: refused, with only %d in the window and one slot", l, cost, now, sum-cost)
			}
		}
	}
	if refused < 1000 {
		t.Errorf("only %d refusals", refused)
	}
}

func mostInAnyWindow(times []int64, window int64) int {
	slices.Sort(times)
	worst, first := 0, 0
	for i := range times {
		for times[i]-times[first] >= window {
			first++
		}
		worst = max(worst, i-first+1)
	}
	return worst
}

func take(t *testing.T, m *Model, l Limit, cost, now int64) Decision {
	t.Helper()
	d, err := m.Take(l, cost, now)
	if err != nil {
		t.Fatalf("%+v: %v", l, err)
	}
	return d
}

func TestTagsSeparateWhatDoesNotFit(t *testing.T) {
	base := Limit{Kind: FixedWindow, Count: 1, Period: second}
	seen := map[string]bool{}
	for _, l := range []Limit{base, {Kind: FixedWindow, Period: 2 * second}, {Kind: FixedWindow, Period: second, Offset: 1},
		{Kind: FixedWindow, Calendar: Day, Zone: time.UTC}, {Kind: FixedWindow, Calendar: Month, Zone: time.UTC},
		{Kind: SlidingCounter, Period: second}, {Kind: SlidingCounter, Period: 2 * second}, {Kind: SlidingLog, Period: second},
		{Kind: SlidingLog, Period: 2 * second}, {Kind: TokenBucket}, {Kind: LeakyBucket}, {Kind: GCRA}} {
		if tag := l.Tag(); seen[tag] || strings.ContainsAny(tag, "{} ") {
			t.Errorf("%+v: tag %q", l, tag)
		} else {
			seen[tag] = true
		}
	}
	base.Count = 9
	if !seen[base.Tag()] {
		t.Error("a new count starts a new state")
	}
}

// Counting, waiting and giving back in any order never gets more than the
// bound through. Giving back the whole cost does, as time returns some of it.
func TestGivingBackCreatesNothing(t *testing.T) {
	t.Parallel()
	seed := rand.Uint64()
	t.Logf("seed %d", seed)
	naive := func(m *Model, l Limit, cost int64) {
		switch l.Kind {
		case GCRA:
			m.time -= l.interval() * cost
		case TokenBucket:
			_, unit := l.parts()
			m.parts = min(l.Burst*unit, m.parts+cost*unit)
		case LeakyBucket:
			_, unit := l.parts()
			m.parts = max(0, m.parts-cost*unit)
		}
	}
	for _, kind := range Kinds {
		wrong := 0
		for _, simple := range []bool{false, true} {
			r := rand.New(rand.NewPCG(seed, 5))
			returned := 0
			for range 2000 {
				l := Limit{Kind: kind, Count: 1 + r.Int64N(10)}
				l.Period = l.Count * (MinPeriod + r.Int64N(5000))
				var promise bound.Bound = bound.Rolling{Limit: l.Count, Window: l.Period}
				switch kind {
				case FixedWindow:
					promise = bound.Aligned{Limit: l.Count, Window: l.Period}
				case GCRA, TokenBucket, LeakyBucket:
					l.Burst = 1 + r.Int64N(10)
					promise = bound.Rate{Burst: l.Burst, Interval: l.Period / l.Count}
				}
				var m Model
				var kept []bound.Admission
				now := int64(1e15)
				for range 80 {
					if back := r.IntN(12) == 0; back && kind != GCRA { // GCRA does not remember the latest time
						now -= r.Int64N(l.Period)
					}
					now += r.Int64N(2 * l.Period / l.Count)
					if len(kept) > 0 && r.IntN(3) == 0 {
						i := len(kept) - 1 - r.IntN(min(4, len(kept)))
						if simple {
							naive(&m, l, kept[i].Cost)
						} else {
							m.Give(l, kept[i].Cost, kept[i].At, now)
						}
						kept = slices.Delete(kept, i, i+1)
						returned++
						continue
					}
					cost := 1 + r.Int64N(1+l.Capacity()/3)
					if d := take(t, &m, l, cost, now); d.Allowed {
						kept = append(kept, bound.Admission{At: d.At, Cost: cost})
					}
				}
				if v, found, err := bound.Check(kept, promise); err != nil || found && !simple {
					t.Fatalf("%+v: %v %v", l, v, err)
				} else if found {
					wrong++
				}
			}
			if returned < 1000 {
				t.Errorf("%s: only %d returns", kind, returned)
			}
			if kind != GCRA && kind != TokenBucket && kind != LeakyBucket {
				break // nothing returns with time, so the whole cost is right
			}
			if simple && wrong == 0 {
				t.Errorf("%s: this test does not notice the simple, wrong way", kind)
			}
		}
	}
}

// A request is given back after its state has expired and the clock went back.
// The new state never held it, so nothing may come free.
func TestGivingBackToANewState(t *testing.T) {
	for _, kind := range Kinds {
		l := Limit{Kind: kind, Count: 4, Period: 4 * second}
		if kind == GCRA || kind == TokenBucket || kind == LeakyBucket {
			l.Burst = 4
		}
		for _, back := range []int64{1, second, 30 * second} {
			var m Model
			at := take(t, &m, l, 4, 1e15).At
			m = Model{} // expired
			now := at - back
			take(t, &m, l, 4, now)
			m.Give(l, 4, at, now)
			if d := take(t, &m, l, 1, now); d.Allowed {
				t.Errorf("%s, %dµs back: a full state allowed a request: %+v", kind, back, d)
			}
		}
	}
}

// If a limit says that all of its shares are exact, they are.
func TestShares(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	good := 0
	for range 200_000 {
		upTo := func(digits int) int64 { return int64(math.Pow(10, float64(digits)*r.Float64())) }
		l := Limit{Kind: []Kind{TokenBucket, LeakyBucket, GCRA}[r.IntN(3)], Count: upTo(9), Period: 1000 * upTo(10), Burst: upTo(9)}
		if l.Validate() != nil || l.Shares() != nil {
			continue
		}
		good++
		part, err := l.Share(.001 + .999*r.Float64())
		if err != nil && part.Count > 0 && part.Burst > 0 {
			t.Fatalf("%+v is not exact: %v", part, err)
		}
	}
	if good < 10_000 {
		t.Errorf("only %d limits were tried", good)
	}
}
