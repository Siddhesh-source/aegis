// Package replay sends the same random requests to a script and to its model.
// Time is part of the input, so years pass in seconds.
package replay

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"reflect"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/Siddhesh-source/seki/internal/algorithm"
)

// The clock and the expiry of the scripts, moved into the replay's own time.
// The state itself is read and written by the real code.
const clock = `
local now = tonumber(ARGV[#ARGV])
clock = function() return now end
keep = function(key, us)
  redis.call('SET', key .. ':dies', whole(now + (math.ceil(us / 1000) + 1000) * 1000))
  return 86400000
end
for _, functions in ipairs({count, give}) do
  for name, f in pairs(functions) do
    functions[name] = function(key, ...)
      local dies = redis.call('GET', key .. ':dies')
      if dies and now >= tonumber(dies) then redis.call('DEL', key, key .. ':dies') end
      return f(key, ...)
    end
  end
end
`

var scripts = algorithm.NewScripts(clock)

// Around the year 2110. Much later, times themselves would pass the numbers
// that Redis scripts count exactly.
const latest = 4_400_000_000_000_000

// Result of a replay.
type Result struct {
	Steps, Allowed, Mismatches int64
	First                      string // the first mismatch
}

// group is a set of limits that share requests, with their models.
type group struct {
	counts []algorithm.Count
	models []algorithm.Model
	now    int64

	done    []decided // with an ID, the latest last
	forgets bool
	number  int
}

type decided struct {
	request algorithm.Request
	members []int
	answer  algorithm.Answer
	dies    int64 // when a backend that forgets has lost the record
}

// step is one call and what the models say about it.
type step struct {
	request algorithm.Request
	now     int64
	want    algorithm.Answer
	err     error
	back    bool // give back, and whether that has an effect
	effect  bool

	reply []int64 // of the backend
}

// Backend runs steps in order and fills in their replies.
type Backend struct {
	run func(ctx context.Context, steps []*step, around [][]int64) error
	// A record lives for a minute. If forgets is set, that is a minute of the
	// replay's own time.
	forgets bool
}

// OnRedis compares the Lua scripts.
func OnRedis(rdb *redis.Client) Backend {
	return Backend{run: func(ctx context.Context, steps []*step, around [][]int64) error {
		if err := scripts.Load(ctx, rdb); err != nil {
			return err
		}
		pipe := rdb.Pipeline()
		cmds := make([]*redis.Cmd, len(steps))
		for i, s := range steps {
			if s.back {
				cmds[i] = scripts.SendBack(ctx, pipe, s.request, s.want, s.now)
			} else {
				cmds[i] = scripts.Send(ctx, pipe, s.request, around[i], s.now)
			}
		}
		if _, err := pipe.Exec(ctx); err != nil {
			return err
		}
		for i, s := range steps {
			var err error
			if s.back {
				var n int64
				n, err = cmds[i].Int64()
				s.reply = []int64{n}
			} else {
				s.reply, err = cmds[i].Int64Slice()
			}
			if err != nil {
				return err
			}
		}
		return nil
	}}
}

// OnPostgres compares the functions of PostgreSQL.
func OnPostgres(db *pgxpool.Pool) Backend {
	return Backend{forgets: true, run: func(ctx context.Context, steps []*step, around [][]int64) error {
		var b pgx.Batch
		for i, s := range steps {
			if s.back {
				algorithm.QueueBack(&b, s.request, s.want, s.now).QueryRow(func(row pgx.Row) error {
					s.reply = make([]int64, 1)
					return row.Scan(&s.reply[0])
				})
			} else {
				algorithm.Queue(&b, s.request, around[i], s.now).QueryRow(func(row pgx.Row) error { return row.Scan(&s.reply) })
			}
		}
		return db.SendBatch(ctx, &b).Close()
	}}
}

// Run compares steps requests for a single limit of one algorithm.
func Run(ctx context.Context, b Backend, prefix string, kind algorithm.Kind, steps int, seed uint64) (Result, error) {
	return run(ctx, b, prefix, steps, seed, func(r *rand.Rand) []algorithm.Limit { return []algorithm.Limit{Limit(r, kind)} },
		func(r *rand.Rand, g *group) step { return g.decide(r, []int{0}, false) })
}

// Together compares requests that need several limits at once, repeat an ID,
// use it for something else, or are given back.
func Together(ctx context.Context, b Backend, prefix string, steps int, seed uint64) (Result, error) {
	return run(ctx, b, prefix, steps, seed, func(r *rand.Rand) []algorithm.Limit {
		var limits []algorithm.Limit
		for range 5 {
			// Small ones, so that one request can exhaust several.
			for {
				l := Limit(r, algorithm.Kinds[r.IntN(len(algorithm.Kinds))])
				if l.Capacity() <= 1000 && (l.Period == 0 || l.Period <= 3600*1e6) {
					limits = append(limits, l)
					break
				}
			}
		}
		return limits
	}, func(r *rand.Rand, g *group) step {
		if len(g.done) > 0 {
			d := &g.done[len(g.done)-1-r.IntN(min(3, len(g.done)))]
			gone := g.forgets && g.now >= d.dies
			switch what := r.IntN(10); {
			case gone && what < 2: // the ID would be new again: another ID will do
			case what == 0: // the same again
				s := step{request: d.request, now: g.now, want: d.answer}
				s.want.Repeated = true
				return s
			case what == 1: // the same ID for something else
				other := d.request
				other.Asks += "x"
				return step{request: other, now: g.now, err: algorithm.ErrConflict}
			case what < 4:
				s := step{request: d.request, now: g.now, want: d.answer, back: true, effect: d.answer.Allowed && !gone}
				if d.answer.Allowed || d.answer.Returned {
					s.want.Allowed = true // what the caller knows
					if s.effect {
						for i, m := range d.members {
							g.models[m].Give(d.request.Counts[i].Limit, d.request.Cost, d.answer.Limits[i].At, g.now)
						}
						d.answer.Allowed, d.answer.Returned = false, true
					}
					return s
				}
			}
		}
		return g.decide(r, r.Perm(5)[:1+r.IntN(4)], r.IntN(4) > 0)
	})
}

func (g *group) decide(r *rand.Rand, members []int, id bool) step {
	s := step{now: g.now, request: algorithm.Request{Cost: 1}}
	most := int64(algorithm.MaxCount)
	for _, m := range members {
		s.request.Counts = append(s.request.Counts, g.counts[m])
		most = min(most, g.counts[m].Limit.Capacity())
	}
	if r.IntN(3) == 0 {
		s.request.Cost += r.Int64N(most)
	}
	s.want.Allowed = true
	judge := func(decide func(*algorithm.Model, algorithm.Limit) (algorithm.Decision, error)) {
		s.want.Limits = nil
		for i, m := range members {
			d, err := decide(&g.models[m], s.request.Counts[i].Limit)
			if err != nil {
				panic(err) // limits and costs were drawn to be valid
			}
			s.want.Allowed = s.want.Allowed && d.Allowed
			s.want.Limits = append(s.want.Limits, d)
		}
	}
	judge(func(m *algorithm.Model, l algorithm.Limit) (algorithm.Decision, error) {
		return m.Look(l, s.request.Cost, g.now)
	})
	if s.want.Allowed {
		judge(func(m *algorithm.Model, l algorithm.Limit) (algorithm.Decision, error) {
			return m.Take(l, s.request.Cost, g.now)
		})
	}
	if id {
		g.number++
		s.request.Record, s.request.Asks = fmt.Sprintf("%s:id%d", g.counts[0].Key, g.number), fmt.Sprint("cost", s.request.Cost)
		g.done = append(g.done, decided{s.request, members, s.want, g.now + 60_000_000})
	}
	return s
}

func run(ctx context.Context, b Backend, prefix string, steps int, seed uint64,
	limits func(*rand.Rand) []algorithm.Limit, next func(*rand.Rand, *group) step,
) (Result, error) {
	var res Result
	r := rand.New(rand.NewPCG(seed, 1))
	const batch, chain = 500, 200
	var g *group
	for done := 0; done < steps; {
		var sent []*step
		var edges [][]int64
		for ; len(sent) < batch && done < steps; done++ {
			if done%chain == 0 { // new keys
				g = &group{forgets: b.forgets, now: time.Date(2020+r.IntN(80), time.Month(1+r.IntN(12)), 1+r.IntN(28), 0, 0, 0, 0, time.UTC).UnixMicro() + r.Int64N(1e6)}
				for i, l := range limits(r) {
					g.counts = append(g.counts, algorithm.Count{Key: fmt.Sprintf("%s:{%d}:%d", prefix, done/chain, i), Limit: l})
				}
				g.models = make([]algorithm.Model, len(g.counts))
			} else if r.IntN(25) == 0 {
				c := &g.counts[r.IntN(len(g.counts))]
				c.Limit = change(r, c.Limit)
			}
			g.now = min(max(0, g.now+advance(r, g.counts[r.IntN(len(g.counts))].Limit)), latest)
			s := next(r, g)
			around := make([]int64, len(s.request.Counts)) // the edges must fit the time that the script uses
			for i := range s.want.Limits {
				around[i] = s.want.Limits[i].At
			}
			sent, edges = append(sent, &s), append(edges, around)
		}
		if err := b.run(ctx, sent, edges); err != nil {
			return res, err
		}
		for _, s := range sent {
			res.Steps++
			got, same := s.compare()
			if s.want.Allowed {
				res.Allowed++
			}
			if !same {
				if res.Mismatches++; res.First == "" {
					res.First = fmt.Sprintf("%+v at %d, back %v: backend %s, model %+v %v %v", s.request, s.now, s.back, got, s.want, s.err, s.effect)
				}
			}
		}
	}
	return res, nil
}

func (s *step) compare() (got string, same bool) {
	if s.back {
		return fmt.Sprint(s.reply), (s.reply[0] == 1) == s.effect
	}
	a, err := s.request.Parse(s.reply)
	a.Created = 0 // the replay has its own expiry; TestNewKeys looks at this
	return fmt.Sprintf("%+v %v", a, err), errors.Is(err, s.err) && reflect.DeepEqual(a, s.want)
}

// Take runs one request for one limit at a chosen time.
func Take(ctx context.Context, rdb redis.Scripter, key string, l algorithm.Limit, cost, now int64) (algorithm.Decision, error) {
	r := algorithm.Request{Counts: []algorithm.Count{{Key: key, Limit: l}}, Cost: cost}
	if err := scripts.Load(ctx, rdb); err != nil {
		return algorithm.Decision{}, err
	}
	reply, err := scripts.Send(ctx, rdb, r, []int64{now}, now).Int64Slice()
	if err != nil {
		return algorithm.Decision{}, err
	}
	a, err := r.Parse(reply)
	if err != nil {
		return algorithm.Decision{}, err
	}
	return a.Limits[0], nil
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
