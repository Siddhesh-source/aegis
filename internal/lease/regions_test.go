package lease

import (
	"context"
	"errors"
	"math/rand/v2"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/Siddhesh-source/seki/internal/algorithm"
	"github.com/Siddhesh-source/seki/internal/storage"
	"github.com/Siddhesh-source/seki/internal/testenv"
)

// far is the way from one region to the coordinator. While it is cut, a call
// may be lost before the coordinator hears it, or after.
type far struct {
	*counted
	cut   atomic.Bool
	heard bool // half of the calls that are cut
	delay time.Duration
}

var errCut = errors.New("the way to the coordinator is cut")

func (f *far) way(call func() error) error {
	time.Sleep(f.delay)
	if f.cut.Load() {
		if f.heard && rand.IntN(2) == 0 {
			_ = call()
		}
		return errCut
	}
	return call()
}

func (f *far) Decide(ctx context.Context, r algorithm.Request) (a algorithm.Answer, err error) {
	err = f.way(func() (err error) { a, err = f.counted.Decide(ctx, r); return err })
	if err != nil {
		return algorithm.Answer{}, err
	}
	return a, nil
}

func (f *far) GiveBack(ctx context.Context, r algorithm.Request, a algorithm.Answer) (done bool, err error) {
	err = f.way(func() (err error) { done, err = f.counted.GiveBack(ctx, r, a); return err })
	return done && err == nil, err
}

type simulated struct {
	*Region
	*far
	nodes [2]storage.Backend // of one region, with nothing in common but its Redis
}

// region starts a simulated one: a Redis of its own, and a slow way.
func region(t *testing.T, coordinator *counted, delay, last time.Duration) *simulated {
	c := redis.NewClient(&redis.Options{Addr: testenv.Redis(t).Addr})
	t.Cleanup(func() { c.Close() })
	s := &simulated{far: &far{counted: coordinator, delay: delay}}
	for i := range s.nodes {
		s.Region = NewRegion(c)
		s.last = last
		s.nodes[i] = s.For(s.far, func(ctx context.Context, f func(context.Context) error) error { return f(ctx) })
	}
	return s
}

// Scenario A12, simulated: two regions are cut off and joined again 50 times.
// They give out a window to the last request that is not lost, and never more.
func TestRegionsApart(t *testing.T) {
	coordinator := server(t)
	regions := []*simulated{region(t, coordinator, 5*time.Millisecond, 400*time.Millisecond), region(t, coordinator, 5*time.Millisecond, 400*time.Millisecond)}
	day := algorithm.Limit{Kind: algorithm.FixedWindow, Count: 20_000, Period: 24 * 3600 * 1e6}
	refills := algorithm.Limit{Kind: algorithm.TokenBucket, Count: 1000, Period: 1e6, Burst: 1000}
	var window, bucket atomic.Int64
	regions[0].heard, regions[1].heard = true, true
	ctx, stop := context.WithCancel(t.Context())
	start := time.Now()
	var wg sync.WaitGroup
	for _, s := range regions {
		for i := range 8 {
			wg.Go(func() {
				for ; ctx.Err() == nil; time.Sleep(time.Millisecond) {
					for limit, sum := range map[*algorithm.Limit]*atomic.Int64{&day: &window, &refills: &bucket} {
						a, err := s.nodes[i%2].Decide(t.Context(), hot("apart", *limit, 1, 100))
						if err != nil && !errors.Is(err, errCut) {
							t.Error(err)
						}
						if a.Allowed {
							sum.Add(1)
						}
					}
				}
			})
		}
	}
	for i := range 50 {
		s := regions[i%2]
		s.cut.Store(true)
		time.Sleep(20*time.Millisecond + rand.N(60*time.Millisecond))
		s.cut.Store(false)
		time.Sleep(20*time.Millisecond + rand.N(40*time.Millisecond))
	}
	stop()
	wg.Wait()
	took := time.Since(start).Seconds()
	t.Logf("%d of 20,000 in the window, %d from the bucket in %.1fs", window.Load(), bucket.Load(), took)
	if n := window.Load(); n > 20_000 || n < 5000 {
		t.Errorf("%d of a window of 20,000", n)
	}
	// b + r × (T + 1 s), as CONSISTENCY.md says.
	if n := float64(bucket.Load()); n > 1000+1000*(took+1.4) || n < 500*took {
		t.Errorf("%.0f from the bucket in %.1fs", n, took)
	}
}

// What a region has not spent goes back once, also if it was cut off.
func TestRegionReturns(t *testing.T) {
	coordinator := server(t)
	s := region(t, coordinator, 0, time.Second)
	a := ask(t, s.nodes[0], hot("rest", hour, 1, 100))
	if !a.Allowed || a.Limits[0].Remaining != 99 {
		t.Fatalf("got %+v", a)
	}
	if done, err := s.nodes[1].GiveBack(t.Context(), hot("rest", hour, 1, 100), a); !done || err != nil {
		t.Errorf("not given back into the budget: %v", err)
	}
	s.cut.Store(true)
	time.Sleep(1200 * time.Millisecond) // the budget is over, and cannot be returned
	s.cut.Store(false)
	if a := ask(t, coordinator, hot("rest", hour, 901, 0)); a.Allowed || a.Limits[0].Remaining != 900 {
		t.Errorf("while the region is cut off: %+v, want 900 left", a)
	}
	time.Sleep(1200 * time.Millisecond)
	if a := ask(t, coordinator, hot("rest", hour, 901, 0)); !a.Allowed || a.Limits[0].Remaining != 99 {
		t.Errorf("after it has returned: %+v, want 99 left", a)
	}
	if n := s.Wasted(); n != 0 {
		t.Errorf("%d are wasted", n)
	}
}

// A coordinator that has nothing more does not make callers wait.
func TestRegionUsedUp(t *testing.T) {
	coordinator := server(t)
	s := region(t, coordinator, 100*time.Millisecond, RegionTime)
	few := algorithm.Limit{Kind: algorithm.FixedWindow, Count: 10, Period: 3600 * 1e6}
	allowed := 0
	for ask(t, s.nodes[0], hot("few", few, 1, 100)).Allowed {
		allowed++
	}
	start := time.Now()
	for range 100 {
		if a := ask(t, s.nodes[0], hot("few", few, 1, 100)); a.Allowed {
			allowed++
		} else if a.Limits[0].Retry < 1 {
			t.Fatalf("got %+v", a)
		}
	}
	if took := time.Since(start); took > 100*time.Millisecond || allowed > 10 {
		t.Errorf("100 refusals took %s, and %d were allowed", took, allowed)
	}
}

// A node that freezes while it asks cannot put a budget that is over.
func TestLateBudget(t *testing.T) {
	coordinator := server(t)
	s := region(t, coordinator, 400*time.Millisecond, 300*time.Millisecond)
	if _, err := s.nodes[0].Decide(t.Context(), hot("frozen", hour, 1, 100)); err == nil {
		t.Error("it spent a budget that was over")
	}
	if a := ask(t, coordinator, hot("frozen", hour, 1, 0)); a.Limits[0].Remaining != 999 {
		t.Errorf("%d are left, want 999", a.Limits[0].Remaining)
	}
}

// A region is lost with all that it holds. After the time of a budget, the
// other one gets all that refills.
func TestLostRegion(t *testing.T) {
	coordinator := server(t)
	last := 500 * time.Millisecond
	regions := []*simulated{region(t, coordinator, 5*time.Millisecond, last), region(t, coordinator, 5*time.Millisecond, last)}
	refills := algorithm.Limit{Kind: algorithm.TokenBucket, Count: 1000, Period: 1e6, Burst: 1000}
	use := func(s *simulated, d time.Duration, wg *sync.WaitGroup) *atomic.Int64 {
		var n atomic.Int64
		for i := range 8 {
			wg.Go(func() {
				for end := time.Now().Add(d); time.Now().Before(end); time.Sleep(2 * time.Millisecond) {
					if ask(t, s.nodes[i%2], hot("lost", refills, 1, 1000)).Allowed {
						n.Add(1)
					}
				}
			})
		}
		return &n
	}
	var wg sync.WaitGroup
	use(regions[0], time.Second, &wg)
	use(regions[1], time.Second, &wg)
	wg.Wait() // the first region is never heard of again
	regions[0].cut.Store(true)
	use(regions[1], last, &wg)
	wg.Wait()
	n := use(regions[1], time.Second, &wg)
	wg.Wait()
	if got := n.Load(); got < 900 {
		t.Errorf("the other region got %d of 1,000 in a second", got)
	}
}
