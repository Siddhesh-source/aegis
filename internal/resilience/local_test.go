package resilience

import (
	"fmt"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Siddhesh-source/seki/internal/algorithm"
)

func hourly(key string, n int64) algorithm.Count {
	return algorithm.Count{Key: key, Limit: algorithm.Limit{Kind: algorithm.SlidingCounter, Count: n, Period: time.Hour.Microseconds()}}
}

func TestLocalCountsAllOrNone(t *testing.T) {
	l := NewLocal(10)
	both := []algorithm.Count{hourly("a", 3), hourly("b", 5)}
	for i := range 5 {
		if _, ok := l.Decide(both, 1, true); ok != (i < 3) {
			t.Errorf("request %d: allowed %v", i, ok)
		}
	}
	if d, _ := l.Decide(both[1:], 1, false); d[0].Remaining != 2 {
		t.Errorf("b has %d left, want 2: a refusal has counted", d[0].Remaining)
	}
}

// Its memory has an end. Full, it refuses new keys and forgets no old one.
func TestLocalIsBounded(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := NewLocal(100)
		for i := range 1000 {
			if _, ok := l.Decide([]algorithm.Count{hourly(fmt.Sprint(i), 1)}, 1, true); ok != (i < 100) {
				t.Fatalf("key %d: allowed %v", i, ok)
			}
		}
		for i := range 100 {
			if _, ok := l.Decide([]algorithm.Count{hourly(fmt.Sprint(i), 1)}, 1, true); ok {
				t.Fatalf("key %d started afresh", i)
			}
		}
		time.Sleep(3 * time.Hour)
		for i := range 100 {
			if _, ok := l.Decide([]algorithm.Count{hourly(fmt.Sprint("later", i), 1)}, 1, true); !ok {
				t.Fatalf("no room for key %d after the old ones ended", i)
			}
		}
	})
}
