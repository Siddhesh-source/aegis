package adaptive

import (
	"context"
	"math"
	"math/rand/v2"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/Siddhesh-source/seki/internal/testenv"
)

func direct(ctx context.Context, f func(context.Context) error) error { return f(ctx) }

func shares(t *testing.T) (*Shares, *testenv.Backend) {
	b := testenv.Redis(t)
	c := redis.NewClient(&redis.Options{Addr: b.Addr})
	t.Cleanup(func() { c.Close() })
	return New(c, direct), b
}

var rule = Rule{Target: 100, Floor: .2, Default: .5, Pause: 20 * time.Millisecond, Stale: 300 * time.Millisecond}

// Scenario A15: the service slows down and recovers, and its delay swings all
// the time. The limit settles, changes at most once in a pause, and stays
// between floor and ceiling.
func TestSwingingLoad(t *testing.T) {
	s, _ := shares(t)
	share, changed := rule.Default, time.Time{}
	// follow lets the service carry this part of the limit, and returns how
	// often the share changed in the second half.
	follow := func(carries float64) (late int) {
		for start := time.Now(); time.Since(start) < 1200*time.Millisecond; time.Sleep(time.Millisecond) {
			signal := rule.Target * share / carries * (.95 + .1*rand.Float64())
			sent := time.Now()
			now, err := s.Report(t.Context(), "seki:{a}:swing", rule, signal)
			if err != nil {
				t.Fatal(err)
			}
			if now < rule.Floor || now > 1 {
				t.Fatalf("a share of %v", now)
			}
			if now == share {
				continue
			}
			if d := time.Since(changed); d < rule.Pause {
				t.Errorf("two changes in %s", d)
			}
			if share, changed = now, sent; time.Since(start) > 600*time.Millisecond {
				late++
			}
		}
		return late
	}
	for _, carries := range []float64{.8, .4, .8, .1, 5} {
		late := follow(carries)
		want := min(1, max(rule.Floor, carries))
		if math.Abs(share-want) > .15*want || late > 1 {
			t.Errorf("a service that carries %v of the limit got %v, with %d late changes", carries, share, late)
		}
	}
}

// Without news, the default counts: from the service, and from Redis.
func TestOldSignals(t *testing.T) {
	s, b := shares(t)
	const key = "seki:{a}:old"
	if got := s.Share(key, rule); got != rule.Default {
		t.Errorf("at the start: %v", got)
	}
	bad := func() float64 {
		var share float64
		for start := time.Now(); time.Since(start) < 200*time.Millisecond; time.Sleep(5 * time.Millisecond) {
			var err error
			if share, err = s.Report(t.Context(), key, rule, 1e6); err != nil {
				t.Fatal(err)
			}
		}
		s.refresh(t.Context())
		return share
	}
	if share := bad(); share != rule.Floor || s.Share(key, rule) != share {
		t.Errorf("a service that stands still got %v, and the node uses %v", share, s.Share(key, rule))
	}
	time.Sleep(rule.Stale)
	s.refresh(t.Context())
	if got := s.Share(key, rule); got != rule.Default {
		t.Errorf("without signals: %v", got)
	}
	bad()
	b.Freeze(t)
	defer b.Thaw(t)
	time.Sleep(rule.Stale)
	if got := s.Share(key, rule); got != rule.Default {
		t.Errorf("without Redis: %v", got)
	}
}
