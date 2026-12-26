package lease

import (
	"context"
	_ "embed"
	"fmt"
	"strconv"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/Siddhesh-source/seki/internal/algorithm"
	"github.com/Siddhesh-source/seki/internal/policy"
	"github.com/Siddhesh-source/seki/internal/storage"
)

//go:embed regions.lua
var regionsLua string

const (
	// RegionTime is how long the budget of a region lasts, or until its window
	// ends if that is earlier.
	RegionTime = 5 * time.Second

	early = 4                      // a region asks for more when this part of the time is left
	tight = 100 * time.Millisecond // between two questions about a limit that is nearly used up
)

// Region holds budgets in the Redis of one region. All nodes there spend them,
// and a coordinator far away grants them.
//
// The end of a budget counts on the clock of that Redis, from before the
// coordinator was asked. So a node that freezes in between cannot make a
// budget longer.
type Region struct {
	client redis.Scripter
	script *redis.Script
	last   time.Duration

	mu     sync.Mutex
	asking map[algorithm.Count]*question
	scarce map[algorithm.Count]scarce
	wasted int64
}

// scarce is a limit whose coordinator had less than the region wanted.
type scarce struct {
	size  int64     // that was granted
	until time.Time // nobody asks before
	ends  time.Time // after that it is a limit like others
	retry time.Duration
}

// NewRegion returns the budgets in this Redis.
func NewRegion(c redis.Scripter) *Region {
	return &Region{client: c, script: redis.NewScript(regionsLua), last: RegionTime,
		asking: map[algorithm.Count]*question{}, scarce: map[algorithm.Count]scarce{}}
}

// Wasted is how much was granted, and neither spent nor given back.
func (r *Region) Wasted() int64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.wasted
}

// Caller makes a call to the Redis of the region, if it is there.
type Caller func(ctx context.Context, f func(context.Context) error) error

// For offers the regional profile on top of a coordinator.
func (r *Region) For(coordinator storage.Backend, call Caller) storage.Backend {
	return regional{coordinator, r, call}
}

type regional struct {
	storage.Backend // the coordinator
	region          *Region
	call            Caller
}

func (regional) Profile() policy.Profile { return policy.Regional }

func (l regional) run(ctx context.Context, key string, args ...any) (reply []string, err error) {
	// A cluster client may send this again after a timeout. Then the region
	// spends twice what it has, or puts a grant that is there already.
	err = l.call(ctx, func(ctx context.Context) (err error) {
		var got any
		if got, err = l.region.script.Run(ctx, l.region.client, []string{key + ":r"}, args...).Result(); err != nil {
			return err
		}
		if n, ok := got.(int64); ok {
			reply = []string{strconv.FormatInt(n, 10)}
			return nil
		}
		all, _ := got.([]any)
		for _, v := range all {
			s, _ := v.(string)
			reply = append(reply, s)
		}
		if len(reply) < 7 || (len(reply)-7)%3 != 0 {
			return fmt.Errorf("unexpected reply of %d values", len(reply))
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("budgets of the region: %w", err)
	}
	return reply, nil
}

// spent is what the region says about a request.
type spent struct {
	enough, ask      bool
	now, left, reset int64
	paid             uint64
	rate             int64 // what the region is asked for in a second
}

// spend takes from the budgets of the region, and returns those that are over.
func (l regional) spend(ctx context.Context, c algorithm.Count, cost int64) (s spent, err error) {
	v, err := l.run(ctx, key(c), "spend", cost, (l.region.last / early).Microseconds())
	if err != nil {
		return s, err
	}
	n := make([]int64, len(v))
	for i := range v {
		if n[i], err = strconv.ParseInt(v[i], 10, 64); err != nil {
			return s, fmt.Errorf("budgets of the region: %w", err)
		}
	}
	for i := 7; i < len(n); i += 3 {
		go l.giveRest(context.WithoutCancel(ctx), c, uint64(n[i]), n[i+1], n[i+2])
	}
	return spent{n[0] == 1, n[5] == 1, n[1], n[2], n[3], uint64(n[4]), n[6]}, nil
}

func key(c algorithm.Count) string { return c.Key + ":" + c.Limit.Tag() }
