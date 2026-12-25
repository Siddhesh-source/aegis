package main

import (
	"math/rand/v2"

	"github.com/Siddhesh-source/aegis/internal/algorithm"
)

type study struct {
	Limit   string            `json:"limit"`
	Seed    uint64            `json:"seed"`
	Traffic map[string]counts `json:"traffic"`
}

type counts struct {
	Requests       int     `json:"requests"`
	WronglyAllowed int     `json:"wrongly_allowed"`
	WronglyRefused int     `json:"wrongly_refused"`
	WrongPercent   float64 `json:"wrong_percent"`
	Admitted       int     `json:"admitted"`
	ExactAdmitted  int     `json:"admitted_by_an_exact_log"`
	WorstMinute    int     `json:"most_admitted_in_any_minute"`
}

// studySlidingCounter judges each answer of the counter by an exact count of
// what the counter itself admitted in the last minute.
func studySlidingCounter() study {
	const minute, limit, windows = 60_000_000, 100, 2000
	l := algorithm.Limit{Kind: algorithm.SlidingCounter, Count: limit, Period: minute}
	out := study{Limit: "100 in a minute, 2000 minutes", Seed: 1, Traffic: map[string]counts{}}

	even := func(perMinute float64) func(*rand.Rand, int64) int64 {
		return func(r *rand.Rand, _ int64) int64 { return int64(r.ExpFloat64() * minute / perMinute) }
	}
	for name, gap := range map[string]func(*rand.Rand, int64) int64{
		"even, 90% of the limit":   even(90),
		"even, 100% of the limit":  even(100),
		"even, 200% of the limit":  even(200),
		"even, 1000% of the limit": even(1000),
		// Bursts of about 60 within a second, 40 seconds apart.
		"bursts": func(r *rand.Rand, _ int64) int64 {
			if r.IntN(60) == 0 {
				return int64(r.ExpFloat64() * 40 * 1e6)
			}
			return r.Int64N(33_333)
		},
		// Somebody who knows the edges: everything at the end of every second
		// window, then as much as gets through in the next.
		"hostile": func(_ *rand.Rand, now int64) int64 {
			in := now % (2 * minute)
			switch {
			case in < minute-1000:
				return minute - 1000 - in
			case in < minute:
				return 5
			}
			return 50_000
		},
	} {
		r := rand.New(rand.NewPCG(out.Seed, 3))
		var m algorithm.Model
		var c counts
		var recent, exact []int64 // admitted in the last minute, by the counter and by an exact log
		start := int64(28_000_000) * minute
		for now := start; now < start+windows*minute; now += gap(r, now) {
			for len(recent) > 0 && now-recent[0] >= minute {
				recent = recent[1:]
			}
			for len(exact) > 0 && now-exact[0] >= minute {
				exact = exact[1:]
			}
			if len(exact) < limit {
				exact = append(exact, now)
				c.ExactAdmitted++
			}
			d, err := m.Take(l, 1, now)
			if err != nil {
				panic(err) // the limit above is a constant
			}
			c.Requests++
			fits := len(recent) < limit
			if d.Allowed && !fits {
				c.WronglyAllowed++
			} else if !d.Allowed && fits {
				c.WronglyRefused++
			}
			if d.Allowed {
				recent = append(recent, now)
				c.Admitted++
				c.WorstMinute = max(c.WorstMinute, len(recent))
			}
		}
		c.WrongPercent = 100 * float64(c.WronglyAllowed+c.WronglyRefused) / float64(c.Requests)
		out.Traffic[name] = c
	}
	return out
}
