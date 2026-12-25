// Package replay sends the same random requests to a script and to its model.
// Time is part of the input, so years pass in seconds.
package replay

import (
	"context"
	"fmt"
	"math/rand/v2"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/Siddhesh-source/aegis/internal/algorithm"
)

// The clock and the expiry of a script, moved into the replay's own time. The
// state itself is read and written by the real code.
const clock = `
clock = function() return tonumber(KEYS[2]) end
keep = function(us)
  redis.call('SET', KEYS[3], whole(clock() + (math.ceil(us / 1000) + 1000) * 1000))
  return 86400000
end
local dies = redis.call('GET', KEYS[3])
if dies and clock() >= tonumber(dies) then redis.call('DEL', key, KEYS[3]) end
`

var scripts = algorithm.Scripts(clock)

// Around the year 2110. Much later, times themselves would pass the numbers
// that Redis scripts count exactly.
const latest = 4_400_000_000_000_000

// Result of a replay.
type Result struct {
	Steps, Allowed, Mismatches int64
	First                      string // the first mismatch
}

// Run compares steps requests. It uses keys that begin with prefix.
func Run(ctx context.Context, rdb *redis.Client, prefix string, kind algorithm.Kind, steps int, seed uint64) (Result, error) {
	if err := scripts[kind].Load(ctx, rdb).Err(); err != nil {
		return Result{}, err
	}
	var res Result
	r := rand.New(rand.NewPCG(seed, 1))
	const batch, chain = 500, 200
	type step struct {
		limit algorithm.Limit
		cost  int64
		at    int64
		want  algorithm.Decision
		cmd   *redis.Cmd
	}
	var model algorithm.Model
	var limit algorithm.Limit
	var now int64
	var key string
	for done := 0; done < steps; {
		pipe := rdb.Pipeline()
		var sent []step
		for ; len(sent) < batch && done < steps; done++ {
			if done%chain == 0 { // a new key
				key = fmt.Sprintf("%s:{%d}", prefix, done/chain)
				model, limit = algorithm.Model{}, Limit(r, kind)
				now = time.Date(2020+r.IntN(80), time.Month(1+r.IntN(12)), 1+r.IntN(28), 0, 0, 0, 0, time.UTC).UnixMicro() + r.Int64N(1e6)
			} else if r.IntN(25) == 0 {
				limit = change(r, limit)
			}
			cost := int64(1)
			if r.IntN(3) == 0 {
				cost += r.Int64N(limit.Capacity())
			}
			now = min(max(0, now+advance(r, limit)), latest)
			want, err := model.Take(limit, cost, now)
			if err != nil {
				return res, fmt.Errorf("%+v: %w", limit, err)
			}
			// The edges must fit the time that the script uses.
			cmd := scripts[kind].EvalSha(ctx, pipe, []string{key, fmt.Sprint(now), key + ":dies"}, limit.Args(cost, want.At)...)
			sent = append(sent, step{limit, cost, now, want, cmd})
		}
		if _, err := pipe.Exec(ctx); err != nil {
			return res, fmt.Errorf("%s: %w", kind, err)
		}
		for _, s := range sent {
			reply, err := s.cmd.Int64Slice()
			if err != nil {
				return res, err
			}
			got, again, err := algorithm.Parse(reply)
			if err != nil {
				return res, err
			}
			res.Steps++
			if got.Allowed {
				res.Allowed++
			}
			if again || got != s.want {
				if res.Mismatches++; res.First == "" {
					res.First = fmt.Sprintf("%+v cost %d at %d: script %+v, model %+v", s.limit, s.cost, s.at, got, s.want)
				}
			}
		}
	}
	return res, nil
}

// Take runs a script once at a chosen time.
func Take(ctx context.Context, rdb redis.Scripter, key string, l algorithm.Limit, cost, now int64) (algorithm.Decision, error) {
	reply, err := scripts[l.Kind].Run(ctx, rdb, []string{key, fmt.Sprint(now), key + ":dies"}, l.Args(cost, now)...).Int64Slice()
	if err != nil {
		return algorithm.Decision{}, err
	}
	d, _, err := algorithm.Parse(reply)
	return d, err
}

// Limit draws a valid limit, small ones and extreme ones.
func Limit(r *rand.Rand, kind algorithm.Kind) algorithm.Limit {
	for {
		l := algorithm.Limit{Kind: kind, Count: size(r, 40), Period: size(r, 45)}
		switch kind {
		case algorithm.TokenBucket, algorithm.LeakyBucket, algorithm.GCRA:
			l.Burst = size(r, 40)
		case algorithm.SlidingLog:
			l.Count = size(r, 8)
		case algorithm.FixedWindow:
			switch r.IntN(4) {
			case 0:
				l.Calendar, l.Period = algorithm.Day, 0
				if r.IntN(2) == 0 {
					l.Calendar = algorithm.Month
				}
				l.Zone = zones[r.IntN(len(zones))]
			case 1:
				l.Offset = r.Int64N(l.Period)
			}
		}
		if l.Validate() == nil {
			return l
		}
	}
}

// Offsets without rules for summer: the test with real zones is separate, as
// it depends on the zone data of the machine.
var zones = []*time.Location{time.UTC, time.FixedZone("+0530", 19800), time.FixedZone("-0800", -28800)}

// size draws a number of any length up to so many bits.
func size(r *rand.Rand, bits int) int64 { return 1 + r.Int64N(1<<r.IntN(bits+1)) }

// change draws new numbers that go on with the old state.
func change(r *rand.Rand, old algorithm.Limit) algorithm.Limit {
	for {
		l := old
		fresh := Limit(r, l.Kind)
		l.Count = fresh.Count
		if l.Burst > 0 {
			l.Burst = fresh.Burst
			if r.IntN(2) == 0 {
				l.Period = fresh.Period
			}
		}
		if r.IntN(2) == 0 { // close to the old ones
			l.Count = max(1, old.Count+r.Int64N(5)-2)
		}
		if l.Validate() == nil && l.Tag() == old.Tag() {
			return l
		}
	}
}

// advance draws how far the clock moves. Sometimes it goes back.
func advance(r *rand.Rand, l algorithm.Limit) int64 {
	period := l.Period
	if l.Calendar != "" {
		period = 24 * 3600 * 1e6
	}
	switch r.IntN(10) {
	case 0:
		return 0
	case 1:
		return -r.Int64N(2 * period)
	case 2:
		return r.Int64N(3 * period)
	case 3:
		return period
	default: // about the time in which one or a few requests come back
		return r.Int64N(max(2, 4*period/l.Count))
	}
}
