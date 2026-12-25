package storage_test

import (
	"cmp"
	"context"
	"fmt"
	"os"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Siddhesh-source/aegis/internal/algorithm"
	"github.com/Siddhesh-source/aegis/internal/evidence"
	"github.com/Siddhesh-source/aegis/internal/storage"
	"github.com/Siddhesh-source/aegis/internal/testenv"
)

// failover is what one of them did to callers.
type failover struct {
	How      string  `json:"how"`
	Admitted int64   `json:"admitted"`  // acknowledged since the last one
	Lost     int64   `json:"lost"`      // of those, no longer counted: this much can be admitted again
	WorstKey int64   `json:"worst_key"` // most lost for a single limit
	Failed   int64   `json:"failed"`    // requests without an answer
	Gap      float64 `json:"gap_seconds"`
}

// under keeps one caller busy on each of 32 limits while fail runs, and then
// compares what callers were told with what the backend still knows.
func under(t *testing.T, b storage.Backend, how []string, fail func(how string)) []failover {
	t.Helper()
	limit := algorithm.Limit{Kind: algorithm.SlidingCounter, Count: algorithm.MaxCount, Period: algorithm.MaxPeriod}
	type caller struct {
		sync.Mutex
		told, before, failed int64
		last                 time.Time
		gap                  time.Duration
	}
	callers := make([]caller, 32)
	ask := func(ctx context.Context, i int) (int64, error) {
		ctx, cancel := context.WithTimeout(ctx, time.Second)
		defer cancel()
		a, err := b.Decide(ctx, algorithm.Request{Counts: []algorithm.Count{{Key: fmt.Sprintf("{%d}", i), Limit: limit}}, Cost: 1})
		if err != nil {
			return 0, err
		}
		if !a.Allowed {
			t.Errorf("a limit that nobody can reach refused: %+v", a)
		}
		return limit.Count - a.Limits[0].Remaining, nil // counted so far
	}
	var stop atomic.Bool
	var wg sync.WaitGroup
	defer wg.Wait()
	defer stop.Store(true)
	for i := range callers {
		c := &callers[i]
		wg.Go(func() {
			for !stop.Load() {
				c.Lock()
				_, err := ask(t.Context(), i)
				if now := time.Now(); err != nil {
					c.failed++
				} else {
					if !c.last.IsZero() {
						c.gap = max(c.gap, now.Sub(c.last))
					}
					c.told++
					c.last = now
				}
				c.Unlock()
				time.Sleep(5 * time.Millisecond) // lets the test in, and does not hammer a dead server
			}
		})
	}

	var all []failover
	for _, h := range how {
		time.Sleep(500 * time.Millisecond)
		fail(h)
		time.Sleep(200 * time.Millisecond)
		f := failover{How: h}
		for i := range callers {
			c := &callers[i]
			c.Lock()
			var counted int64
			var err error
			for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(20 * time.Millisecond) {
				if counted, err = ask(t.Context(), i); err == nil {
					break
				}
				if c.failed++; time.Now().After(deadline) {
					c.Unlock()
					t.Fatalf("no recovery after %s: %v", h, err)
				}
			}
			c.told++
			lost := max(0, c.told-counted)
			f.Admitted += c.told - c.before
			f.Lost += lost
			f.WorstKey = max(f.WorstKey, lost)
			f.Failed += c.failed
			f.Gap = max(f.Gap, c.gap.Seconds())
			// From here on, only what is lost next counts.
			c.told, c.before, c.failed, c.gap, c.last = counted, counted, 0, 0, time.Now()
			c.Unlock()
		}
		if f.Admitted < 10*int64(len(callers)) {
			t.Errorf("only %d requests around a failover are no load", f.Admitted)
		}
		all = append(all, f)
	}
	return all
}

// lanes runs 20 failovers on four pairs of servers, half of them of each sort.
func lanes(t *testing.T, name string, sorts [2]string, open func(*testing.T) (storage.Backend, func(string))) []failover {
	t.Helper()
	// Set to the root of a clean repository to publish the numbers.
	root := os.Getenv("AEGIS_PUBLISH")
	var commit string
	if root != "" {
		err := os.Chdir(root)
		if err == nil {
			commit, err = evidence.Commit()
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	var mu sync.Mutex
	var all []failover
	t.Run("pairs", func(t *testing.T) {
		for lane := range 4 {
			t.Run(fmt.Sprint(lane), func(t *testing.T) {
				t.Parallel()
				b, fail := open(t)
				var how []string
				for i := range 5 {
					how = append(how, sorts[(i+lane)%2])
				}
				got := under(t, b, how, fail)
				mu.Lock()
				defer mu.Unlock()
				all = append(all, got...)
			})
		}
	})
	slices.SortFunc(all, func(a, b failover) int { return cmp.Compare(a.How, b.How) })
	for _, f := range all {
		t.Logf("%+v", f)
	}
	if len(all) != 20 {
		t.Fatalf("%d failovers instead of 20", len(all))
	}
	if root != "" {
		if err := evidence.SaveRaw(name, map[string]any{"commit": commit, "date": time.Now().UTC().Format(time.DateOnly),
			"machine": os.Getenv("AEGIS_MACHINE"), "callers": 32, "failovers": all}); err != nil {
			t.Error(err)
		}
	}
	return all
}

// Scenario A06. Redis may forget the last moments; how much is measured.
func TestRedisFailover(t *testing.T) {
	t.Parallel()
	all := lanes(t, "redis-failover", [2]string{"primary killed", "primary frozen, then back"}, func(t *testing.T) (storage.Backend, func(string)) {
		p := testenv.RedisPair(t)
		b, err := storage.OpenRedis(t.Context(), storage.RedisOptions{Addrs: p.Addrs, Master: testenv.Master, Pool: 64, Timeout: time.Second})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { b.Close() })
		return b, func(how string) { p.FailRedis(t, how == "primary killed") }
	})
	for _, f := range all {
		// Not a promise: a sign that a whole state was lost, not its last moments.
		if f.Lost > f.Admitted/2 {
			t.Errorf("more than the last moments were lost: %+v", f)
		}
	}
}

// Nothing that was acknowledged is lost, also if the old primary lives on for
// a while: without its standby it can acknowledge nothing.
func TestPostgresFailover(t *testing.T) {
	t.Parallel()
	all := lanes(t, "postgres-failover", [2]string{"primary stopped first", "primary lives on"}, func(t *testing.T) (storage.Backend, func(string)) {
		b, p := strict(t)
		return b, func(how string) { p.FailPostgres(t, how == "primary stopped first") }
	})
	for _, f := range all {
		if f.Lost > 0 {
			t.Errorf("acknowledged decisions were lost: %+v", f)
		}
	}
}
