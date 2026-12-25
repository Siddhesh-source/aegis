package algorithm_test

import (
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Siddhesh-source/aegis/internal/algorithm"
	"github.com/Siddhesh-source/aegis/internal/algorithm/replay"
	"github.com/Siddhesh-source/aegis/internal/testenv"
)

// The functions are compared with the same models as the scripts.
func TestOnPostgres(t *testing.T) {
	t.Parallel()
	c, err := pgxpool.ParseConfig(testenv.Postgres(t).DSN())
	if err != nil {
		t.Fatal(err)
	}
	c.MaxConns = 20
	db, err := pgxpool.NewWithConfig(t.Context(), c)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	for range 2 { // it can be installed again
		if _, err := db.Exec(t.Context(), algorithm.PostgresSchema, pgx.QueryExecModeSimpleProtocol); err != nil {
			t.Fatal(err)
		}
	}
	replayed := func(t *testing.T, run func(replay.Backend, uint64) (replay.Result, error)) {
		t.Helper()
		seed := uint64(time.Now().UnixNano())
		res, err := run(replay.OnPostgres(db), seed)
		if err != nil {
			t.Fatal(err)
		}
		if res.Mismatches > 0 || res.Allowed == 0 || res.Allowed == res.Steps {
			t.Errorf("seed %d: %d mismatches, %d of %d allowed: %s", seed, res.Mismatches, res.Allowed, res.Steps, res.First)
		}
	}
	t.Run("FunctionsMatchTheirModels", func(t *testing.T) {
		t.Parallel()
		each(t, func(t *testing.T, kind algorithm.Kind) {
			replayed(t, func(b replay.Backend, seed uint64) (replay.Result, error) {
				return replay.Run(t.Context(), b, "pg"+string(kind), kind, 20_000, seed)
			})
		})
	})
	t.Run("SeveralLimitsMatchTheirModels", func(t *testing.T) {
		t.Parallel()
		replayed(t, func(b replay.Backend, seed uint64) (replay.Result, error) {
			return replay.Together(t.Context(), b, "together", 20_000, seed)
		})
	})

	// The clock was far ahead, and a state from then is still there.
	t.Run("GivingBackLongBefore", func(t *testing.T) {
		const now, ahead = 1e15, 1e15 + 1e12
		for _, kind := range algorithm.Kinds {
			l := algorithm.Limit{Kind: kind, Count: 1, Period: 1000}
			if kind == algorithm.TokenBucket || kind == algorithm.LeakyBucket || kind == algorithm.GCRA {
				l.Burst = 1
			}
			r := one("ahead"+string(kind), l, 1)
			r.Record, r.Asks = "record"+string(kind), "x"
			var b pgx.Batch
			var reply []int64
			algorithm.Queue(&b, r, []int64{now}, now).QueryRow(func(row pgx.Row) error { return row.Scan(&reply) })
			algorithm.Queue(&b, one("ahead"+string(kind), l, 1), []int64{ahead}, ahead)
			if err := db.SendBatch(t.Context(), &b).Close(); err != nil {
				t.Fatalf("%s: %v", kind, err)
			}
			a, err := r.Parse(reply)
			if err != nil {
				t.Fatal(err)
			}
			var back pgx.Batch
			algorithm.QueueBack(&back, r, a, now+1)
			if err := db.SendBatch(t.Context(), &back).Close(); err != nil {
				t.Errorf("%s: %v", kind, err)
			}
		}
	})
}
