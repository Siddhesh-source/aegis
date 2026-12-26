// Package algorithm holds the six ways to count: what they promise, a plain
// model of each, and the Redis script that does it atomically.
//
// Times are whole microseconds on the clock of the backend.
// docs/ALGORITHMS.md is the contract.
package algorithm

import (
	"errors"
	"fmt"
	"math/bits"
	"time"
)

// Kind names an algorithm.
type Kind string

// The six algorithms.
const (
	FixedWindow    Kind = "fixed_window"
	TokenBucket    Kind = "token_bucket"
	SlidingCounter Kind = "sliding_window_counter"
	SlidingLog     Kind = "sliding_window_log"
	LeakyBucket    Kind = "leaky_bucket"
	GCRA           Kind = "gcra"
)

// Kinds lists all of them.
var Kinds = []Kind{FixedWindow, TokenBucket, SlidingCounter, SlidingLog, LeakyBucket, GCRA}

// Bounds of the numbers. Redis scripts count in doubles, which are exact up to
// MaxExact.
const (
	MaxExact  = 1 << 53
	MaxCount  = 1 << 40
	MaxLog    = 10_000                    // entries of one sliding log
	MaxLogSQL = 1000                      // the same in PostgreSQL, which writes the whole log each time
	MinPeriod = 1000                      // a millisecond
	MaxPeriod = 366 * 24 * 3600 * 1000000 // a leap year
	maxRefill = 1 << 50                   // 35 years from empty to full
	slots     = 32                        // of a sliding counter, in one period
)

// Calendar is a window that people think in.
type Calendar string

// Days and months begin at midnight in the zone of the limit.
const (
	Day   Calendar = "day"
	Month Calendar = "month"
)

// Limit is Count requests for every Period.
type Limit struct {
	Kind   Kind
	Count  int64
	Period int64 // microseconds

	// Burst is how much a rested caller may take at once. Only for the buckets
	// and GCRA.
	Burst int64

	// Offset moves the edges of a fixed window from the Unix epoch.
	Offset int64

	// Calendar replaces Period and Offset of a fixed window.
	Calendar Calendar
	Zone     *time.Location
}

// ErrInvalid means that the request or the limit can never work. It is not a
// refusal.
var ErrInvalid = errors.New("invalid")

func invalid(format string, a ...any) error {
	return fmt.Errorf("%w: "+format, append([]any{ErrInvalid}, a...)...)
}

// Validate says why a limit cannot be counted exactly. Every number that a
// script can reach stays below MaxExact when it returns nil.
func (l Limit) Validate() error {
	if l.Count < 1 || l.Count > MaxCount {
		return invalid("count must be from 1 to %d", int64(MaxCount))
	}
	if l.Calendar != "" {
		switch {
		case l.Kind != FixedWindow:
			return invalid("only a fixed window follows the calendar")
		case l.Calendar != Day && l.Calendar != Month:
			return invalid("unknown calendar window %q", l.Calendar)
		case l.Zone == nil:
			return invalid("a calendar window needs a time zone")
		case l.Period != 0 || l.Offset != 0:
			return invalid("a calendar window has no period and no offset")
		}
	} else if l.Period < MinPeriod || l.Period > MaxPeriod {
		return invalid("period must be from 1ms to 366 days")
	}
	if l.Offset != 0 && (l.Kind != FixedWindow || l.Offset < 0 || l.Offset >= l.Period) {
		return invalid("only a fixed window has an offset, from 0 to less than its period")
	}

	switch l.Kind {
	case TokenBucket, LeakyBucket, GCRA:
		if l.Burst < 1 || l.Burst > MaxCount {
			return invalid("burst must be from 1 to %d", int64(MaxCount))
		}
	case FixedWindow, SlidingCounter, SlidingLog:
		if l.Burst != 0 {
			return invalid("%s has no burst", l.Kind)
		}
	default:
		return invalid("unknown algorithm %q", l.Kind)
	}

	switch l.Kind {
	case TokenBucket, LeakyBucket:
		gain, unit := l.parts()
		if above(l.Burst, unit, MaxExact-gain) || ceilDiv(l.Burst*unit, gain) > maxRefill {
			return invalid("burst is too large for this rate to be exact; use a shorter period")
		}
	case GCRA:
		if above(l.interval(), l.Burst, maxRefill) {
			return invalid("burst is too large for this rate to be exact; use a shorter period")
		}
		// An interval is a whole number of microseconds, rounded up.
		if l.interval()*l.Count-l.Period > l.Period/100 {
			return invalid("rounding would lower this rate by more than 1%%; use %s", TokenBucket)
		}
	case SlidingLog:
		if l.Count > MaxLog {
			return invalid("a log holds at most %d requests; use %s or %s", MaxLog, GCRA, SlidingCounter)
		}
	}
	return nil
}

// Capacity is the largest cost of one request.
func (l Limit) Capacity() int64 {
	if l.Burst > 0 {
		return l.Burst
	}
	return l.Count
}

func (l Limit) validateCost(cost int64) error {
	if cost < 1 || cost > l.Capacity() {
		return invalid("cost must be from 1 to %d", l.Capacity())
	}
	return nil
}

// Share returns the part of a limit that one node may give out alone. A log
// becomes a sliding counter: it needs little memory and never allows more.
func (l Limit) Share(share float64) (Limit, error) {
	l.Count = int64(float64(l.Count) * share)
	if l.Burst > 0 {
		if l.Burst = int64(float64(l.Burst) * share); l.Burst == 0 {
			return l, invalid("this share of the burst is less than one request")
		}
	}
	if l.Count == 0 {
		return l, invalid("this share of the limit is less than one request")
	}
	if l.Kind == SlidingLog {
		l.Kind = SlidingCounter
	}
	return l, l.Validate()
}

// Shares says why some share of a limit could not be counted exactly, or not go
// on with the state of the whole.
func (l Limit) Shares() error {
	switch l.Kind {
	case SlidingLog:
		return invalid("a share of a log has no exact state of its own; use %s", SlidingCounter)
	case TokenBucket, LeakyBucket:
		// A share may have no common divisor. Rounding can double the ratio.
		if above(l.Burst, l.Period, MaxExact-l.Count) || ceilDiv(l.Burst*l.Period, l.Count) > maxRefill/2 {
			return invalid("burst is too large for every share of this rate to be exact; use a shorter period")
		}
	case GCRA:
		if l.Count > l.Period/100 || above(l.interval(), l.Burst, maxRefill/2) {
			return invalid("some shares of this rate would not be exact; use %s, or a shorter period", TokenBucket)
		}
	}
	return nil
}

// Tag is the part of a key that says which state fits this limit. While it
// stays the same, new numbers go on with the old state.
func (l Limit) Tag() string {
	switch l.Kind {
	case FixedWindow:
		if l.Calendar != "" {
			return fmt.Sprintf("f%s@%s", l.Calendar, l.Zone)
		}
		return fmt.Sprintf("f%d+%d", l.Period, l.Offset)
	case SlidingCounter:
		return fmt.Sprintf("c%d", l.Period)
	case SlidingLog:
		return fmt.Sprintf("s%d", l.Period)
	case TokenBucket:
		return "t"
	case LeakyBucket:
		return "l"
	default:
		return "g"
	}
}

// interval is the time between two requests of a GCRA limit.
func (l Limit) interval() int64 { return ceilDiv(l.Period, l.Count) }

// slot is the length of one slot of a sliding counter.
func (l Limit) slot() int64 { return ceilDiv(l.Period, slots) }

// parts splits a token so that a whole number of parts comes back each
// microsecond.
func (l Limit) parts() (gain, unit int64) {
	a, b := l.Count, l.Period
	for b != 0 {
		a, b = b, a%b
	}
	return l.Count / a, l.Period / a
}

// edges are the calendar windows around a time: the one before, its own, and
// the one after.
func (l Limit) edges(now int64) [4]int64 {
	y, m, d := time.UnixMicro(now).In(l.Zone).Date()
	var e [4]int64
	for i := range e {
		if l.Calendar == Month {
			e[i] = time.Date(y, m+time.Month(i-1), 1, 0, 0, 0, 0, l.Zone).UnixMicro()
		} else {
			e[i] = time.Date(y, m, d+i-1, 0, 0, 0, 0, l.Zone).UnixMicro()
		}
	}
	return e
}

// above reports a*b > most, for positive numbers, without overflow.
func above(a, b, most int64) bool {
	hi, lo := bits.Mul64(uint64(a), uint64(b))
	return hi > 0 || lo > uint64(most)
}

func ceilDiv(a, b int64) int64 { return (a + b - 1) / b }
