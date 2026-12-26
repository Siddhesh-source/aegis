package resilience

import (
	"context"
	"errors"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Siddhesh-source/seki/internal/algorithm"
	"github.com/Siddhesh-source/seki/internal/storage"
)

// fake is a backend that a test controls.
type fake struct {
	storage.Backend
	mu    sync.Mutex
	calls int
	do    func(context.Context) error
}

func (f *fake) Decide(ctx context.Context, _ algorithm.Request) (algorithm.Answer, error) {
	f.mu.Lock()
	f.calls++
	do := f.do
	f.mu.Unlock()
	return algorithm.Answer{Allowed: true}, do(ctx)
}

func (f *fake) set(do func(context.Context) error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.do, f.calls = do, 0
}

func fine(context.Context) error   { return nil }
func broken(context.Context) error { return errors.New("connection refused") }
func hangs(ctx context.Context) error {
	<-ctx.Done()
	return ctx.Err()
}

var options = Options{Timeout: 20 * time.Millisecond, Places: 4, Failures: 5, Pause: time.Second, MaxPause: 4 * time.Second}

func ask(t *testing.T, b storage.Backend) error {
	_, err := b.Decide(t.Context(), algorithm.Request{})
	return err
}

// Many callers meet a backend that hangs: all are answered in time, and then
// the backend is left alone.
func TestHangingBackend(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := &fake{do: hangs}
		g := NewGate(options)
		b := g.For("shop", f)
		var wg sync.WaitGroup
		for range 100 {
			wg.Go(func() {
				start := time.Now()
				if err := ask(t, b); !errors.Is(err, ErrAway) {
					t.Errorf("got %v, want %v", err, ErrAway)
				}
				if d := time.Since(start); d > options.Timeout*3/2 {
					t.Errorf("answered after %v", d)
				}
			})
		}
		wg.Wait()
		for !g.Away() {
			_ = ask(t, b)
		}
		f.set(hangs)
		for range 1000 {
			start := time.Now()
			if err := ask(t, b); !errors.Is(err, ErrAway) || time.Since(start) > 0 {
				t.Fatalf("got %v after %v, want an answer at once", err, time.Since(start))
			}
		}
		if f.calls != 0 {
			t.Errorf("%d calls to a backend that is away", f.calls)
		}
	})
}

// A backend that stalls for some calls and is slow for a moment afterwards
// leaves callers without a place. That is its fault, so they get the failure
// mode and not "too many requests".
func TestWaitingBehindAStall(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		o := options
		o.Places, o.Failures, o.Silence = 64, 20, 100*time.Millisecond
		g := NewGate(o)
		stall := time.Now().Add(50 * time.Millisecond)
		slow, end := stall.Add(40*time.Millisecond), stall.Add(60*time.Millisecond)
		var calls atomic.Int64
		f := &fake{do: func(ctx context.Context) error {
			wait, now := time.Millisecond, time.Now()
			switch {
			case now.Before(stall) || !now.Before(end) || calls.Add(1)%8 == 0:
			case now.Before(slow):
				wait += slow.Sub(now)
			default:
				wait = 15 * time.Millisecond // new connections, all at once
			}
			select {
			case <-time.After(wait):
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		}}
		b := g.For("shop", f)
		var busy, away atomic.Int64
		var wg sync.WaitGroup
		for start := time.Now(); time.Since(start) < 200*time.Millisecond; time.Sleep(180 * time.Microsecond) {
			wg.Go(func() {
				switch err := ask(t, b); {
				case errors.Is(err, ErrBusy):
					busy.Add(1)
				case errors.Is(err, ErrAway):
					away.Add(1)
				}
			})
		}
		wg.Wait()
		if busy.Load() > 0 || away.Load() == 0 || g.Away() {
			t.Errorf("%d are refused and %d get the failure mode, want none and some; away: %v", busy.Load(), away.Load(), g.Away())
		}
	})
}

// A stall fails all calls under way at once. The gate stays open, and callers
// that come during the stall get the failure mode, not a refusal.
func TestShortStall(t *testing.T) {
	for _, c := range []struct {
		stall time.Duration
		away  bool
	}{{60 * time.Millisecond, false}, {300 * time.Millisecond, true}} {
		synctest.Test(t, func(t *testing.T) {
			o := options
			o.Places, o.Failures, o.Silence = 64, 20, 100*time.Millisecond
			g := NewGate(o)
			begin := time.Now().Add(50 * time.Millisecond)
			f := &fake{do: func(ctx context.Context) error {
				wait := time.Millisecond
				if now := time.Now(); !now.Before(begin) {
					wait += max(0, begin.Add(c.stall).Sub(now))
				}
				select {
				case <-time.After(wait):
					return nil
				case <-ctx.Done():
					return ctx.Err()
				}
			}}
			b := g.For("shop", f)
			var wg sync.WaitGroup
			away := false
			for start := time.Now(); time.Since(start) < 400*time.Millisecond; time.Sleep(180 * time.Microsecond) {
				wg.Go(func() {
					if err := ask(t, b); errors.Is(err, ErrBusy) {
						t.Errorf("a stall of %v: %v", c.stall, err)
					}
				})
				away = away || g.Away()
			}
			wg.Wait()
			if away != c.away {
				t.Errorf("a stall of %v: away is %v, want %v", c.stall, away, c.away)
			}
		})
	}
}

// One call at a time finds out whether the backend is back.
func TestReturn(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := &fake{do: broken}
		var seen []bool
		o := options
		o.Changed = func(away bool) { seen = append(seen, away) }
		g := NewGate(o)
		b := g.For("shop", f)
		for range o.Failures {
			_ = ask(t, b)
		}
		f.set(broken)
		down := time.Now()
		for time.Since(down) < time.Minute {
			_ = ask(t, b)
			time.Sleep(10 * time.Millisecond)
		}
		if f.calls < 60/4 || f.calls > 40 {
			t.Errorf("%d tests in a minute", f.calls)
		}

		f.set(func(context.Context) error { time.Sleep(10 * time.Millisecond); return nil })
		up := time.Now()
		for g.Away() {
			var wg sync.WaitGroup
			for range 50 {
				wg.Go(func() { _ = ask(t, b) })
			}
			wg.Wait()
			if f.calls > 1 {
				t.Fatalf("%d calls tested at the same time", f.calls)
			}
			time.Sleep(10 * time.Millisecond)
		}
		if d := time.Since(up); d > o.MaxPause+50*time.Millisecond {
			t.Errorf("back after %v", d)
		}
		if err := ask(t, b); err != nil {
			t.Error(err)
		}
		if !slices.Equal(seen, []bool{true, false}) {
			t.Errorf("changes: %v", seen)
		}
	})
}

// Nodes that lost the backend together come back one by one.
func TestNodesReturnApart(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var mu sync.Mutex
		var back []time.Duration
		start := time.Now()
		var wg sync.WaitGroup
		for range 100 {
			wg.Go(func() {
				f := &fake{do: broken}
				g := NewGate(options)
				b := g.For("shop", f)
				for range options.Failures {
					_ = ask(t, b)
				}
				f.set(fine)
				for g.Away() {
					_ = ask(t, b)
					time.Sleep(time.Millisecond)
				}
				mu.Lock()
				back = append(back, time.Since(start))
				mu.Unlock()
			})
		}
		wg.Wait()
		slices.Sort(back)
		for i := range len(back) - 25 {
			if back[i+25]-back[i] < 50*time.Millisecond {
				t.Fatalf("25 of 100 nodes came back within %v", back[i+25]-back[i])
			}
		}
	})
}

// A flood is not a failure: it must not switch policies to their failure mode.
func TestFloodIsNotAnOutage(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := &fake{do: func(context.Context) error { time.Sleep(options.Timeout / 5); return nil }}
		g := NewGate(options)
		b := g.For("shop", f)
		var wg sync.WaitGroup
		var mu sync.Mutex
		got := map[error]int{}
		for range 500 {
			wg.Go(func() {
				err := ask(t, b)
				mu.Lock()
				got[err]++
				mu.Unlock()
			})
		}
		wg.Wait()
		if got[nil] < 2*options.Places || got[ErrBusy] != 500-got[nil] || g.Away() || g.Waiting() != 0 {
			t.Errorf("got %v, away %v, %d wait", got, g.Away(), g.Waiting())
		}
	})
}

// A namespace with few calls does not wait behind one with many.
func TestNamespacesTakeTurns(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := &fake{do: func(context.Context) error { time.Sleep(time.Millisecond); return nil }}
		g := NewGate(options)
		loud, quiet := g.For("loud", f), g.For("quiet", f)
		var wg sync.WaitGroup
		for range 1000 {
			wg.Go(func() { _ = ask(t, loud) })
		}
		synctest.Wait()
		for range 20 {
			start := time.Now()
			if err := ask(t, quiet); err != nil || time.Since(start) > 3*time.Millisecond {
				t.Errorf("got %v after %v", err, time.Since(start))
			}
		}
		wg.Wait()
	})
}

// Callers that leave say nothing about the backend, and block nobody.
func TestCallersThatLeave(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := &fake{do: hangs}
		g := NewGate(options)
		b := g.For("shop", f)
		for range 10 {
			ctx, cancel := context.WithTimeout(t.Context(), time.Millisecond)
			var wg sync.WaitGroup
			for range 10 {
				wg.Go(func() {
					if _, err := b.Decide(ctx, algorithm.Request{}); !errors.Is(err, context.DeadlineExceeded) || errors.Is(err, ErrAway) {
						t.Errorf("got %v", err)
					}
				})
			}
			wg.Wait()
			cancel()
		}
		f.set(fine)
		if err := ask(t, b); err != nil || g.Away() || g.Waiting() != 0 || g.running != 0 {
			t.Errorf("got %v, away %v, %d wait, %d run", err, g.Away(), g.Waiting(), g.running)
		}
	})
}

// A backend that answers "no" is there.
func TestComplaintsAreAnswers(t *testing.T) {
	f := &fake{do: func(context.Context) error { return algorithm.ErrConflict }}
	g := NewGate(options)
	for range 100 {
		if err := ask(t, g.For("shop", f)); !errors.Is(err, algorithm.ErrConflict) || errors.Is(err, ErrAway) {
			t.Fatal(err)
		}
	}
	if g.Away() {
		t.Error("the backend counts as away")
	}
}
