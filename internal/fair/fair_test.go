package fair

import (
	"context"
	"fmt"
	"math"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/Siddhesh-source/seki/internal/algorithm"
	"github.com/Siddhesh-source/seki/internal/testenv"
)

var second = algorithm.Limit{Kind: algorithm.TokenBucket, Count: 1000, Period: 1e6, Burst: 1000}

type member struct {
	name            string
	weight, reserve float64
	wants           int // in a round
}

func shares(t *testing.T) *Shares {
	c := redis.NewClient(&redis.Options{Addr: testenv.Redis(t).Addr})
	t.Cleanup(func() { c.Close() })
	return New(c, func(ctx context.Context, f func(context.Context) error) error { return f(ctx) })
}

// next waits for the start of a round.
func next() {
	time.Sleep(time.Until(time.Now().Truncate(time.Second).Add(time.Second + 5*time.Millisecond)))
}

// play lets all ask at an even pace for one round, the largest first, and says
// what each got.
func play(t *testing.T, s *Shares, key string, all []member) map[string]float64 {
	t.Helper()
	reserved := 0.0
	for _, m := range all {
		reserved += m.reserve
	}
	next()
	got := map[string]float64{}
	const steps, cost = 10, 10
	for range steps {
		for _, m := range all {
			for range m.wants / steps / cost {
				a, err := s.Take(t.Context(), Ask{Key: key, Member: m.name, Cost: cost, Weight: m.weight, Reserve: m.reserve, Reserved: reserved, Limit: second})
				if err != nil {
					t.Fatal(err)
				}
				if a.Allowed {
					got[m.name] += cost
				} else if a.Wait <= 0 || a.Wait > time.Second {
					t.Errorf("wait %s", a.Wait)
				}
			}
		}
	}
	return got
}

func expect(t *testing.T, what string, got, want map[string]float64) {
	t.Helper()
	for name, n := range want {
		if math.Abs(got[name]-n) > 20 {
			t.Errorf("%s: %s got %.0f, want %.0f of %v", what, name, got[name], n, got)
		}
	}
}

// A noisy member takes nothing from the others, weights count, and what one
// does not want goes to those who do.
func TestShares(t *testing.T) {
	s := shares(t)
	all := []member{{"noisy", 1, 0, 5000}, {"a", 1, 0, 1000}, {"heavy", 2, 0, 1000}, {"small", 1, 0, 100}}
	play(t, s, "seki:{f}:weights", all) // nobody knows the demand yet
	expect(t, "weights", play(t, s, "seki:{f}:weights", all), map[string]float64{"noisy": 225, "a": 225, "heavy": 450, "small": 100})
	alone := all[:1]
	play(t, s, "seki:{f}:weights", alone)
	if got := play(t, s, "seki:{f}:weights", alone); got["noisy"] < 950 {
		t.Errorf("the noisy one alone got %v", got)
	}
}

// Scenario A14: the reserve is there at once, however long the flood has
// lasted, and the low class keeps its minimum.
func TestReserve(t *testing.T) {
	s := shares(t)
	flood := []member{{"low", 1, .1, 5000}, {"high", 9, .3, 0}}
	play(t, s, "seki:{f}:classes", flood)
	expect(t, "flood", play(t, s, "seki:{f}:classes", flood), map[string]float64{"low": 700})
	flood[1].wants = 300
	expect(t, "first round of the high class", play(t, s, "seki:{f}:classes", flood), map[string]float64{"low": 700, "high": 300})
	flood[1].wants = 5000
	play(t, s, "seki:{f}:classes", flood)
	expect(t, "both", play(t, s, "seki:{f}:classes", flood), map[string]float64{"low": 160, "high": 840})
}

// Who asks only in every other round gets through a flood, at the latest at the
// second time.
func TestSeldom(t *testing.T) {
	s := shares(t)
	flood := []member{{"noisy", 1, 0, 5000}}
	play(t, s, "seki:{f}:seldom", flood)
	for i := range 3 {
		play(t, s, "seki:{f}:seldom", flood)
		a, err := s.Take(t.Context(), Ask{Key: "seki:{f}:seldom", Member: "quiet", Cost: 1, Weight: 1, Limit: second})
		if err != nil || a.Allowed != (i > 0) {
			t.Errorf("time %d: %+v %v", i+1, a, err)
		}
		play(t, s, "seki:{f}:seldom", flood)
	}
}

// Who starts late in a round is not taken for a small one in the next.
func TestLateStart(t *testing.T) {
	s := shares(t)
	flood := []member{{"noisy", 1, 0, 5000}}
	play(t, s, "seki:{f}:late", flood)
	play(t, s, "seki:{f}:late", flood)
	ask := func() bool {
		a, err := s.Take(t.Context(), Ask{Key: "seki:{f}:late", Member: "new", Cost: 10, Weight: 1, Limit: second})
		if err != nil {
			t.Fatal(err)
		}
		return a.Allowed
	}
	next()
	play(t, s, "seki:{f}:late", flood)
	time.Sleep(time.Until(time.Now().Truncate(time.Second).Add(800 * time.Millisecond)))
	for range 8 { // 400 in a second
		ask()
	}
	next()
	got := 0
	for range 40 {
		if ask() {
			got += 10
		}
	}
	if got < 350 {
		t.Errorf("it got %d of 400", got)
	}
}

// More members than the capacity take turns.
func TestNobodyStarves(t *testing.T) {
	s := shares(t)
	few := algorithm.Limit{Kind: algorithm.TokenBucket, Count: 10, Period: 1e6, Burst: 10}
	through := map[string]int{}
	next()
	for start := time.Now(); time.Since(start) < 6*time.Second; time.Sleep(20 * time.Millisecond) {
		for i := range 30 {
			name := fmt.Sprint("m", i)
			a, err := s.Take(t.Context(), Ask{Key: "seki:{f}:many", Member: name, Cost: 1, Weight: 1, Limit: few})
			if err != nil {
				t.Fatal(err)
			}
			if a.Allowed {
				through[name]++
			}
		}
	}
	sum := 0
	for _, n := range through {
		sum += n
	}
	if len(through) != 30 || sum > 80 || sum < 40 {
		t.Errorf("%d of 30 got through, %d times", len(through), sum)
	}
}

// A repetition of a request takes nothing, and what was not used comes back.
func TestRepeatedAndReturned(t *testing.T) {
	s := shares(t)
	next()
	a := Ask{Key: "seki:{f}:id", Memo: "seki:{f}:m:1", Member: "a", Cost: 1000, Weight: 1, Limit: second}
	for range 2 {
		if got, err := s.Take(t.Context(), a); err != nil || !got.Allowed {
			t.Fatalf("got %+v %v", got, err)
		}
	}
	next()
	a.Memo = ""
	if got, _ := s.Take(t.Context(), a); !got.Allowed {
		t.Fatalf("in the next round: %+v", got)
	}
	if got, _ := s.Take(t.Context(), a); got.Allowed {
		t.Error("twice the capacity")
	}
	if err := s.Back(t.Context(), a); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.Take(t.Context(), a); !got.Allowed {
		t.Errorf("after the return: %+v", got)
	}
}
