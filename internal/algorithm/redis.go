package algorithm

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"time"

	"github.com/redis/go-redis/v9"
)

var (
	//go:embed lua/prelude.lua
	prelude string
	//go:embed lua/fixed_window.lua
	fixedWindow string
	//go:embed lua/token_bucket.lua
	tokenBucket string
	//go:embed lua/sliding_counter.lua
	slidingCounter string
	//go:embed lua/sliding_log.lua
	slidingLog string
	//go:embed lua/leaky_bucket.lua
	leakyBucket string
	//go:embed lua/gcra.lua
	gcra string
)

var bodies = map[Kind]string{
	FixedWindow: fixedWindow, TokenBucket: tokenBucket, SlidingCounter: slidingCounter,
	SlidingLog: slidingLog, LeakyBucket: leakyBucket, GCRA: gcra,
}

var scripts = Scripts("")

// Scripts returns the script of each algorithm. A replay adds Lua code that
// replaces the clock; servers add nothing.
func Scripts(extra string) map[Kind]*redis.Script {
	s := map[Kind]*redis.Script{}
	for kind, body := range bodies {
		s[kind] = redis.NewScript(prelude + extra + body)
	}
	return s
}

// Decision is the answer for one request.
type Decision struct {
	Allowed   bool
	Remaining int64 // what is left for a request right now
	Retry     int64 // after a refusal: microseconds until the same request fits, if nobody else asks
	Reset     int64 // microseconds until nothing counts any more
	At        int64 // when it was judged; never goes back for one key, except with GCRA
}

// Take checks and counts one request in a single atomic step.
//
// The client must not repeat commands by itself (MaxRetries: -1). After a lost
// answer nobody knows whether the request was counted. NOSCRIPT is different:
// it is certain that nothing ran, so the script is sent again.
func Take(ctx context.Context, rdb redis.Scripter, key string, l Limit, cost int64) (Decision, error) {
	if err := errors.Join(l.Validate(), l.validateCost(cost)); err != nil {
		return Decision{}, err
	}
	// This clock only guesses which edges the script will need. Redis decides,
	// and asks for others if the guess was wrong.
	around := time.Now().UnixMicro()
	for range 3 {
		reply, err := scripts[l.Kind].Run(ctx, rdb, []string{key + ":" + l.Tag()}, l.Args(cost, around)...).Int64Slice()
		if err != nil {
			return Decision{}, fmt.Errorf("%s: %w", l.Kind, err)
		}
		d, again, err := Parse(reply)
		if err != nil {
			return Decision{}, fmt.Errorf("%s: %w", l.Kind, err)
		}
		if !again {
			return d, nil
		}
		around = d.At
	}
	return Decision{}, fmt.Errorf("%s: the clock of the backend moves too fast", l.Kind)
}

// Args are the arguments of the script. Calendar windows send the edges
// around a time.
func (l Limit) Args(cost, around int64) []any {
	switch l.Kind {
	case TokenBucket, LeakyBucket:
		gain, unit := l.parts()
		return []any{cost, gain, unit, l.Burst}
	case GCRA:
		return []any{cost, l.interval(), l.interval() * l.Burst}
	case FixedWindow:
		args := []any{cost, l.Count, l.Period, l.Offset}
		if l.Calendar != "" {
			for _, e := range l.edges(around) {
				args = append(args, e)
			}
		}
		return args
	case SlidingCounter:
		return []any{cost, l.Count, l.Period, l.slot()}
	default:
		return []any{cost, l.Count, l.Period}
	}
}

// Parse reads the reply of a script. If again is true, the script counted
// nothing and needs the edges around d.At.
func Parse(reply []int64) (d Decision, again bool, err error) {
	switch {
	case len(reply) == 2 && reply[0] == -1:
		return Decision{At: reply[1]}, true, nil
	case len(reply) == 5:
		return Decision{Allowed: reply[0] == 1, Remaining: reply[1], Retry: reply[2], Reset: reply[3], At: reply[4]}, false, nil
	}
	return Decision{}, false, fmt.Errorf("unexpected reply of %d numbers", len(reply))
}
