package load

import (
	"context"
	"errors"
	"math/rand/v2"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Siddhesh-source/aegis/internal/bound"
)

// A server that stops for one second makes every request late that was due in
// that second. With one worker, most of them wait inside the rig.
func TestStoppedServerShowsInTheLatency(t *testing.T) {
	for _, workers := range []int{1, 200} {
		start := time.Now()
		stopFrom, stopTo := start.Add(200*time.Millisecond), start.Add(1200*time.Millisecond)
		r, err := Run(t.Context(), Plan{Rate: 100, Duration: 2 * time.Second, Workers: workers, Timeout: 5 * time.Second}, nil,
			func(context.Context, int) (Answer, error) {
				if now := time.Now(); now.After(stopFrom) && now.Before(stopTo) {
					time.Sleep(stopTo.Sub(now))
				}
				return Answer{}, nil
			})
		if err != nil {
			t.Fatal(err)
		}
		// Half of all requests were due during the stop, evenly from 1 s to 0.
		if r.P95 < 700*time.Millisecond || r.Max < 900*time.Millisecond {
			t.Errorf("%d workers: the stop is hidden: p95 %v, max %v", workers, r.P95, r.Max)
		}
		if workers == 1 && r.LateP99 < 700*time.Millisecond {
			t.Errorf("the rig does not admit that it was late itself: %v", r.LateP99)
		}
		if r.Sent != 200 {
			t.Errorf("%d workers sent %d", workers, r.Sent)
		}
	}
}

func TestViolationsAreFound(t *testing.T) {
	var clock atomic.Int64
	send := func(_ context.Context, i int) (Answer, error) {
		if i%10 == 9 {
			return Answer{}, errors.New("no answer")
		}
		key := []string{"good", "bad"}[i%2]
		// One admission each 10 microseconds, then one too many for "bad".
		at := clock.Add(1) * 1000
		if i == 101 {
			at = 1
		}
		if i == 103 || i == 105 {
			at = 2
		}
		return Answer{Key: key, Admitted: i%10 != 8, At: at, Cost: 1}, nil
	}
	r, err := Run(t.Context(), Plan{Rate: 2000, Duration: 100 * time.Millisecond, Workers: 1, Timeout: time.Second}, bound.Rate{Burst: 2, Interval: 1000}, send)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Violations) != 1 || !strings.HasPrefix(r.Violations[0], "bad: 3 admitted") {
		t.Errorf("violations: %q", r.Violations)
	}
	if r.Sent != 200 || r.Failed != 20 || r.Admitted != 160 {
		t.Errorf("sent %d, failed %d, admitted %d", r.Sent, r.Failed, r.Admitted)
	}
}

func TestHalfARunIsNoResult(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	_, err := Run(ctx, Plan{Rate: 10, Duration: time.Minute, Workers: 1, Timeout: time.Second}, nil,
		func(context.Context, int) (Answer, error) { return Answer{}, nil })
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("got %v", err)
	}
}

func TestPercentiles(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	var h, a, b histogram
	var all []time.Duration
	for i := range 50_000 {
		d := time.Duration(r.ExpFloat64()*float64(3*time.Millisecond)) + time.Microsecond
		if i%1000 == 0 {
			d *= 1000
		}
		all = append(all, d)
		h.add(d)
		[]*histogram{&a, &b}[i%2].add(d)
	}
	a.merge(&b)
	slices.Sort(all)
	for _, p := range []float64{.5, .95, .99, .999, 1} {
		want := all[int(p*float64(len(all)))-1]
		got := h.percentile(p)
		if got < want-time.Microsecond || float64(got) > float64(want)*1.017+1000 {
			t.Errorf("p%v: got %v, want %v", p*100, got, want)
		}
		if m := a.percentile(p); m != got {
			t.Errorf("p%v: merged %v, whole %v", p*100, m, got)
		}
	}
	var long histogram
	long.add(1000 * time.Hour)
	if got := long.percentile(.99); got != 1000*time.Hour {
		t.Errorf("a very long one became %v", got)
	}
}
