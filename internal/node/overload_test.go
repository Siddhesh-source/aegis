package node_test

import (
	"runtime"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Siddhesh-source/seki/internal/testenv"
)

// Scenario A09, small: ten times as many callers as a node has places. It
// decides for as many as it can, refuses the others, and is well afterwards.
func TestTenTimesTheLoad(t *testing.T) {
	b := testenv.Redis(t)
	s := prepare(t, b.Addr)
	const places, delay, length = 20, 50 * time.Millisecond, 3 * time.Second
	s.config["max_in_flight"], s.config["namespace_share"] = places, 1
	token := s.one()
	n := s.running()
	over := overGRPC(t, n, nil)
	q := question{Descriptors: map[string]string{"tenant": "large"}}
	if d, err := over.decide(t.Context(), token, q); err != nil || d.Error != "" { // connects
		t.Fatalf("before: got %+v %v", d, err)
	}
	b.Slow(t, delay)
	before := runtime.NumGoroutine()
	var decided, refused atomic.Int64
	var wg sync.WaitGroup
	end := time.Now().Add(length)
	for range 10 * places {
		wg.Go(func() {
			for time.Now().Before(end) {
				d, err := over.decide(t.Context(), token, q)
				switch {
				case err != nil || d.Degraded || !slices.Contains([]string{"", "OVERLOADED"}, d.Error):
					t.Errorf("got %+v %v", d, err)
					return
				case d.Error == "":
					decided.Add(1)
				default:
					refused.Add(1)
					time.Sleep(10 * time.Millisecond)
				}
			}
		})
	}
	wg.Wait()
	b.Slow(t, 0)
	// Half of what the places allow, for a test machine with other work.
	if least := int64(places * length / delay / 2); decided.Load() < least || refused.Load() == 0 {
		t.Errorf("%d decided and %d refused, want at least %d and some", decided.Load(), refused.Load(), least)
	}
	until(t, "the flood has left nothing behind", func() bool { return runtime.NumGoroutine() <= before+places })
	for range 100 {
		if d, err := over.decide(t.Context(), token, q); err != nil || d.Error != "" || d.Degraded {
			t.Fatalf("after: got %+v %v", d, err)
		}
	}
}
