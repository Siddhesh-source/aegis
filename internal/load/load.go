// Package load sends requests on a schedule and reports what came back.
//
// The schedule does not wait for answers. If the server stops for a second,
// the requests of that second are late, and their delay counts from the moment
// they were due. A rig that sends the next request only after the last answer
// would show one slow request, and hide all the others.
package load

import (
	"context"
	"errors"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Siddhesh-source/seki/internal/bound"
)

// Plan says how much to send.
type Plan struct {
	Rate     int           // requests a second
	Duration time.Duration // of the schedule; answers may come later
	Workers  int           // most requests under way at once
	Timeout  time.Duration // for one request, from the moment it is sent

	// Each sees every answer, from many goroutines at once. It may be nil.
	Each func(due, done time.Time, a Answer, err error)
}

// Answer is what a request achieved.
type Answer struct {
	Key      string // the limit it counted against, if one did
	Admitted bool
	Degraded bool  // decided without the backend
	At       int64 // when it was counted, in microseconds of the backend's clock
	Cost     int64
}

// Report is the outcome of a run.
type Report struct {
	Offered  float64          `json:"offered"`  // requests a second, as planned
	Achieved float64          `json:"achieved"` // answered requests a second, until the last answer
	Sent     int64            `json:"sent"`
	Failed   int64            `json:"failed"`
	Failures map[string]int64 `json:"failures"` // by error
	Admitted int64            `json:"admitted"`
	Seconds  float64          `json:"seconds"`

	P50  time.Duration `json:"p50_ns"`
	P95  time.Duration `json:"p95_ns"`
	P99  time.Duration `json:"p99_ns"`
	P999 time.Duration `json:"p999_ns"`
	Max  time.Duration `json:"max_ns"`

	// LateP99 is how late requests left the rig. When it is a large part of
	// P99, the rig or its number of workers is the limit, not the server.
	LateP99 time.Duration `json:"late_p99_ns"`

	Violations []string `json:"violations"` // keys that got more than their bound
}

// Run sends the plan. If b is not nil, every key is checked against it.
func Run(ctx context.Context, p Plan, b bound.Bound, send func(context.Context, int) (Answer, error)) (Report, error) {
	total := int64(float64(p.Rate) * p.Duration.Seconds())
	if p.Rate <= 0 || total <= 0 || p.Workers <= 0 || p.Timeout <= 0 {
		return Report{}, errors.New("load: rate, duration, workers and timeout must be positive")
	}
	type tally struct {
		took, late histogram
		admitted   int64
		failures   map[string]int64 // by error
		counted    map[string][]bound.Admission
		last       time.Time
	}
	tallies := make([]tally, p.Workers)
	var next atomic.Int64
	var wg sync.WaitGroup
	start := time.Now()
	for w := range tallies {
		t := &tallies[w]
		t.counted, t.failures = map[string][]bound.Admission{}, map[string]int64{}
		wg.Go(func() {
			timer := time.NewTimer(0)
			defer timer.Stop()
			for ctx.Err() == nil {
				i := next.Add(1) - 1
				if i >= total {
					return
				}
				due := start.Add(time.Duration(float64(i) / float64(p.Rate) * float64(time.Second)))
				if wait := time.Until(due); wait > 0 {
					timer.Reset(wait)
					select {
					case <-timer.C:
					case <-ctx.Done():
						return
					}
				}
				t.late.add(time.Since(due))
				one, cancel := context.WithTimeout(ctx, p.Timeout)
				a, err := send(one, int(i))
				cancel()
				t.last = time.Now()
				t.took.add(t.last.Sub(due))
				if p.Each != nil {
					p.Each(due, t.last, a, err)
				}
				if err != nil {
					t.failures[err.Error()]++
				} else if a.Admitted {
					t.admitted++
					if b != nil {
						t.counted[a.Key] = append(t.counted[a.Key], bound.Admission{At: a.At, Cost: a.Cost})
					}
				}
			}
		})
	}
	wg.Wait()
	if err := ctx.Err(); err != nil {
		return Report{}, err // half a run is no result
	}

	var took, late histogram
	r := Report{Offered: float64(p.Rate), Violations: []string{}, Failures: map[string]int64{}}
	counted := map[string][]bound.Admission{}
	last := start
	for i := range tallies {
		t := &tallies[i]
		took.merge(&t.took)
		late.merge(&t.late)
		for why, n := range t.failures {
			r.Failures[why] += n
			r.Failed += n
		}
		r.Admitted += t.admitted
		if t.last.After(last) {
			last = t.last
		}
		for key, a := range t.counted {
			counted[key] = append(counted[key], a...)
		}
	}
	for key, a := range counted {
		v, found, err := bound.Check(a, b)
		if err != nil {
			return Report{}, err
		}
		if found {
			r.Violations = append(r.Violations, key+": "+v.String())
		}
	}
	slices.Sort(r.Violations)
	r.Sent = took.n
	// A run shorter than its schedule would flatter the rate.
	r.Seconds = max(last.Sub(start), p.Duration).Seconds()
	r.Achieved = float64(r.Sent-r.Failed) / r.Seconds
	r.P50, r.P95, r.P99, r.P999, r.Max = took.percentile(.5), took.percentile(.95), took.percentile(.99), took.percentile(.999), took.max
	r.LateP99 = late.percentile(.99)
	return r, nil
}
