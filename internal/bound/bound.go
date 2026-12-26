// Package bound judges what a limiter admitted. It knows nothing about how the
// limiter works: it takes every admission with the time of the backend, and
// looks for a stretch of time in which too much got through.
package bound

import (
	"cmp"
	"fmt"
	"math/bits"
	"slices"
)

// Admission is one request that was let through.
type Admission struct {
	At   int64 // microseconds, on the clock of the backend
	Cost int64
}

// Bound is what a limit promises.
type Bound interface {
	// worst returns the stretch that exceeds the bound the most. The
	// admissions are sorted by time.
	worst([]Admission) (Violation, bool)
}

// Violation is a stretch of time, both ends included, with too much in it.
type Violation struct {
	From, To          int64
	Admitted, Allowed int64
}

func (v Violation) String() string {
	return fmt.Sprintf("%d admitted from %d to %d, at most %d allowed", v.Admitted, v.From, v.To, v.Allowed)
}

// Check returns the worst violation, if there is one. An admission without a
// positive cost is an error: it would hide others.
func Check(admissions []Admission, b Bound) (Violation, bool, error) {
	var total int64
	for _, a := range admissions {
		if a.Cost <= 0 || total > maxTotal-a.Cost {
			return Violation{}, false, fmt.Errorf("cannot judge an admission of cost %d after a total of %d", a.Cost, total)
		}
		total += a.Cost
	}
	sorted := slices.SortedStableFunc(slices.Values(admissions), func(a, b Admission) int { return cmp.Compare(a.At, b.At) })
	v, found := b.worst(sorted)
	return v, found, nil
}

const maxTotal = 1 << 40

// Rate allows Burst, and one more for every Interval microseconds that pass.
// Token bucket, leaky bucket and GCRA promise this.
type Rate struct {
	Burst    int64
	Interval int64

	// Slack is how many microseconds the times may be wrong. A caller only
	// knows that its request was counted between sending it and the answer.
	// While Slack is shorter than Interval, it hides less than one request.
	Slack int64
}

// worst finds the stretch with the largest cost*Interval - time. That is the
// largest sum of a run of numbers, so one pass is enough.
func (r Rate) worst(admissions []Admission) (Violation, bool) {
	limit := product(r.Burst, r.Interval).plus(wide{lo: uint64(r.Slack)})
	var excess, worst wide
	var v Violation
	start, sum, found := 0, int64(0), false
	for i, a := range admissions {
		if i > 0 {
			passed := wide{lo: uint64(a.At - admissions[i-1].At)}
			if excess.less(passed) || excess == passed {
				excess, start, sum = wide{}, i, 0
			} else {
				excess = excess.minus(passed)
			}
		}
		excess = excess.plus(product(a.Cost, r.Interval))
		sum += a.Cost
		if limit.less(excess) && worst.less(excess) {
			worst, found = excess, true
			from := admissions[start].At
			v = Violation{From: from, To: a.At, Admitted: sum, Allowed: r.Burst + (a.At-from+r.Slack)/r.Interval}
		}
	}
	return v, found
}

// Rolling allows Limit in every stretch of Window microseconds, wherever it
// starts. The sliding window log promises this. Two admissions exactly one
// window apart are not in the same stretch.
type Rolling struct {
	Limit  int64
	Window int64
}

func (r Rolling) worst(admissions []Admission) (Violation, bool) {
	var v Violation
	first, sum, found := 0, int64(0), false
	for _, a := range admissions {
		sum += a.Cost
		for a.At-admissions[first].At >= r.Window {
			sum -= admissions[first].Cost
			first++
		}
		if sum > r.Limit && sum > v.Admitted {
			v, found = Violation{From: admissions[first].At, To: a.At, Admitted: sum, Allowed: r.Limit}, true
		}
	}
	return v, found
}

// Aligned allows Limit in each window that starts at a multiple of Window
// microseconds after Offset. The fixed window promises this, and no more.
type Aligned struct {
	Limit  int64
	Window int64
	Offset int64
}

func (f Aligned) worst(admissions []Admission) (Violation, bool) {
	var v Violation
	var number, sum int64
	first, found := 0, false
	for i, a := range admissions {
		n := floorDiv(a.At-f.Offset, f.Window)
		if i == 0 || n != number {
			number, sum, first = n, 0, i
		}
		sum += a.Cost
		if sum > f.Limit && sum > v.Admitted {
			v, found = Violation{From: admissions[first].At, To: a.At, Admitted: sum, Allowed: f.Limit}, true
		}
	}
	return v, found
}

func floorDiv(a, b int64) int64 {
	q := a / b
	if a%b != 0 && a < 0 {
		q--
	}
	return q
}

// wide is an unsigned number of 128 bits. A cost times an interval does not
// always fit into 64, and a checker must not overflow silently.
type wide struct{ hi, lo uint64 }

func product(a, b int64) wide {
	hi, lo := bits.Mul64(uint64(a), uint64(b))
	return wide{hi, lo}
}

func (a wide) plus(b wide) wide {
	lo, carry := bits.Add64(a.lo, b.lo, 0)
	hi, _ := bits.Add64(a.hi, b.hi, carry)
	return wide{hi, lo}
}

func (a wide) minus(b wide) wide {
	lo, borrow := bits.Sub64(a.lo, b.lo, 0)
	hi, _ := bits.Sub64(a.hi, b.hi, borrow)
	return wide{hi, lo}
}

func (a wide) less(b wide) bool { return a.hi < b.hi || a.hi == b.hi && a.lo < b.lo }
