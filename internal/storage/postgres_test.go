package storage_test

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Siddhesh-source/aegis/internal/algorithm"
	"github.com/Siddhesh-source/aegis/internal/storage"
	"github.com/Siddhesh-source/aegis/internal/testenv"
)

func strict(t *testing.T) (*storage.Postgres, *testenv.Pair) {
	t.Helper()
	p := testenv.PostgresPair(t)
	if err := storage.InstallPostgres(t.Context(), p.DSN()); err != nil {
		t.Fatal(err)
	}
	b, err := storage.OpenPostgres(t.Context(), storage.PostgresOptions{DSN: p.DSN(), Pool: 64, Timeout: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { b.Close() })
	return b, p
}

func full(kind algorithm.Kind, n int64) algorithm.Limit {
	l := algorithm.Limit{Kind: kind, Count: n, Period: algorithm.MaxPeriod}
	switch kind {
	case algorithm.TokenBucket, algorithm.LeakyBucket, algorithm.GCRA:
		l.Count, l.Period, l.Burst = 1, 3600*1e6, n
	}
	return l
}

func TestStrict(t *testing.T) {
	t.Parallel()
	b, p := strict(t)
	ask := func(ctx context.Context, key string, l algorithm.Limit) (algorithm.Answer, error) {
		return b.Decide(ctx, algorithm.Request{Counts: []algorithm.Count{{Key: key, Limit: l}}, Cost: 1})
	}

	t.Run("ManyAtOnce", func(t *testing.T) {
		for _, kind := range algorithm.Kinds {
			var allowed atomic.Int64
			var wg sync.WaitGroup
			for range 300 {
				wg.Go(func() {
					a, err := ask(t.Context(), "many"+string(kind), full(kind, 100))
					if err != nil {
						t.Error(err)
					}
					if a.Allowed {
						allowed.Add(1)
					}
				})
			}
			wg.Wait()
			if n := allowed.Load(); n != 100 {
				t.Errorf("%s: %d of 300 were allowed, for a limit of 100", kind, n)
			}
		}
	})

	// Requests that name the same limits in different orders must not wait for
	// each other in a circle.
	t.Run("NoDeadlock", func(t *testing.T) {
		var wg sync.WaitGroup
		for range 32 {
			wg.Go(func() {
				for range 10 {
					r := algorithm.Request{Cost: 1}
					for _, i := range rand.Perm(4) {
						r.Counts = append(r.Counts, algorithm.Count{Key: fmt.Sprint("order", i), Limit: full(algorithm.GCRA, 1000)})
					}
					if _, err := b.Decide(t.Context(), r); err != nil {
						t.Error(err)
						return
					}
				}
			})
		}
		wg.Wait()
	})

	t.Run("ExpiredRowsAreRemoved", func(t *testing.T) {
		short := algorithm.Limit{Kind: algorithm.SlidingLog, Count: 5, Period: 1000}
		if _, err := ask(t.Context(), "short", short); err != nil {
			t.Fatal(err)
		}
		if _, err := ask(t.Context(), "long", full(algorithm.SlidingLog, 5)); err != nil {
			t.Fatal(err)
		}
		for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(100 * time.Millisecond) {
			if _, err := b.Clean(t.Context()); err != nil {
				t.Fatal(err)
			}
			left := p.SQL(t, "SELECT string_agg(key, ' ') FROM aegis.state WHERE key ~ '^(short|long)'")
			if strings.HasPrefix(left, "long:") {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("left: %s", left)
			}
		}
	})

	// The last one, as it takes the standby away.
	t.Run("NothingWithoutTheStandby", func(t *testing.T) {
		l := full(algorithm.FixedWindow, 100)
		p.StopStandby(t)
		start := time.Now()
		ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
		defer cancel()
		if a, err := ask(ctx, "alone", l); err == nil {
			t.Errorf("the primary decided alone: %+v", a)
		}
		if took := time.Since(start); took > 2*time.Second {
			t.Errorf("the refusal took %v", took)
		}

		// Somebody ends the wait. PostgreSQL calls that a success, with a warning.
		done := make(chan error, 1)
		go func() {
			_, err := ask(t.Context(), "cancelled", l)
			done <- err
		}()
		for {
			if n := p.SQL(t, "SELECT count(pg_cancel_backend(pid)) FROM pg_stat_activity WHERE wait_event = 'SyncRep' AND query LIKE '%decide%'"); n != "0" {
				break
			}
			time.Sleep(20 * time.Millisecond)
		}
		if err := <-done; err == nil {
			t.Error("a commit on one server was called safe")
		}

		p.StartStandby(t)
		if a, err := ask(t.Context(), "alone", l); err != nil || !a.Allowed {
			t.Errorf("after the standby came back: %+v, %v", a, err)
		}
	})
}

func TestPostgresWithoutStandbyIsRefused(t *testing.T) {
	t.Parallel()
	dsn := testenv.Postgres(t).DSN()
	if err := storage.InstallPostgres(t.Context(), dsn); err != nil {
		t.Fatal(err)
	}
	if _, err := storage.OpenPostgres(t.Context(), storage.PostgresOptions{DSN: dsn, Pool: 1, Timeout: 5 * time.Second}); !errors.Is(err, storage.ErrUnsafe) {
		t.Errorf("a PostgreSQL without a synchronous standby: %v", err)
	}
}
