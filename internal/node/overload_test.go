package node_test

import (
	"runtime"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Siddhesh-source/seki/internal/testenv"
)

// A batch needs room for what it does at once, not for all of its items.
func TestBatchLargerThanTheRoom(t *testing.T) {
	b := testenv.Redis(t)
	s := prepare(t, b.Addr)
	s.config["max_in_flight"], s.config["namespace_share"] = 16, 1
	entry, token := client("one", "vault")
	s.json("clients.json", object{"clients": []object{entry}})
	n := s.running()
	b.Slow(t, 100*time.Millisecond)
	defer b.Slow(t, 0)
	qs := make([]question, 40)
	for i := range qs {
		qs[i] = question{Descriptors: map[string]string{"tenant": strconv.Itoa(i)}}
	}
	start := time.Now()
	all, got, err := overREST(t, n, nil).batch(t.Context(), token, qs)
	if err != nil || len(all) != len(qs) {
		t.Fatalf("got %+v %v", got, err)
	}
	for i, d := range all {
		if !d.Allowed || d.Error != "" {
			t.Errorf("item %d: got %+v", i, d)
		}
	}
	if took := time.Since(start); took < 300*time.Millisecond {
		t.Errorf("40 items took %v: more than 16 were under way", took)
	}
}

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
