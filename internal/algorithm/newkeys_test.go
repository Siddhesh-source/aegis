package algorithm_test

import (
	"errors"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Siddhesh-source/seki/internal/algorithm"
	"github.com/Siddhesh-source/seki/internal/testenv"
)

// Threat M3: a request that may not create state creates none, and a refused
// one leaves none behind.
func TestNewKeys(t *testing.T) {
	t.Parallel()
	t.Run("Redis", func(t *testing.T) {
		t.Parallel()
		rdb := connect(t, testenv.Redis(t).Addr)
		testNewKeys(t, func(r algorithm.Request) (algorithm.Answer, error) { return scripts.Decide(t.Context(), rdb, r) },
			func() int64 { return rdb.DBSize(t.Context()).Val() })
	})
	t.Run("PostgreSQL", func(t *testing.T) {
		t.Parallel()
		db, err := pgxpool.New(t.Context(), testenv.Postgres(t).DSN())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(db.Close)
		if _, err := db.Exec(t.Context(), algorithm.PostgresSchema, pgx.QueryExecModeSimpleProtocol); err != nil {
			t.Fatal(err)
		}
		testNewKeys(t, func(r algorithm.Request) (algorithm.Answer, error) {
			const now = 1e15 // a chosen time needs no standby
			around := make([]int64, len(r.Counts))
			for i := range around {
				around[i] = now
			}
			var b pgx.Batch
			var reply []int64
			algorithm.Queue(&b, r, around, now).QueryRow(func(row pgx.Row) error { return row.Scan(&reply) })
			if err := db.SendBatch(t.Context(), &b).Close(); err != nil {
				return algorithm.Answer{}, err
			}
			return r.Parse(reply)
		}, func() (n int64) {
			if err := db.QueryRow(t.Context(), "SELECT (SELECT count(*) FROM seki.state) + (SELECT count(*) FROM seki.record)").Scan(&n); err != nil {
				t.Fatal(err)
			}
			return n
		})
	})
}

func testNewKeys(t *testing.T, decide func(algorithm.Request) (algorithm.Answer, error), stored func() int64) {
	count := func(key string, n int64) algorithm.Count {
		return algorithm.Count{Key: key, Limit: hourly(algorithm.SlidingLog, n)}
	}
	a, b, c, small := count("a", 5), count("b", 5), count("c", 5), count("small", 1)
	for _, s := range []struct {
		name    string
		request algorithm.Request
		want    algorithm.Answer // without its limits
		err     error
		stored  int64
	}{
		{"new, but may not", algorithm.Request{Counts: []algorithm.Count{a, b}, Known: true}, algorithm.Answer{}, algorithm.ErrNewKeys, 0},
		{"the same with an ID", algorithm.Request{Counts: []algorithm.Count{a, b}, Known: true, Record: "r0", Asks: "x"}, algorithm.Answer{}, algorithm.ErrNewKeys, 0},
		{"two new ones", algorithm.Request{Counts: []algorithm.Count{a, b}, Record: "r1", Asks: "x"}, algorithm.Answer{Allowed: true, Created: 2}, nil, 3},
		{"a repetition creates nothing", algorithm.Request{Counts: []algorithm.Count{a, b}, Record: "r1", Asks: "x"}, algorithm.Answer{Allowed: true, Repeated: true}, nil, 3},
		{"and is always answered", algorithm.Request{Counts: []algorithm.Count{a, b}, Record: "r1", Asks: "x", Known: true}, algorithm.Answer{Allowed: true, Repeated: true}, nil, 3},
		{"known ones go on", algorithm.Request{Counts: []algorithm.Count{b, a}, Known: true}, algorithm.Answer{Allowed: true}, nil, 3},
		{"one of two is new", algorithm.Request{Counts: []algorithm.Count{a, c}, Known: true}, algorithm.Answer{}, algorithm.ErrNewKeys, 3},
		{"a small limit", algorithm.Request{Counts: []algorithm.Count{small}}, algorithm.Answer{Allowed: true, Created: 1}, nil, 4},
		{"a refusal creates nothing", algorithm.Request{Counts: []algorithm.Count{small, c}}, algorithm.Answer{}, nil, 4},
	} {
		s.request.Cost = 1
		got, err := decide(s.request)
		if len(got.Limits) > 0 && got.Limits[0].Remaining != 3 && s.name == "known ones go on" {
			t.Errorf("%s: %d left, want 3: something else has counted", s.name, got.Limits[0].Remaining)
		}
		got.Limits = nil
		if !errors.Is(err, s.err) || got.Allowed != s.want.Allowed || got.Repeated != s.want.Repeated || got.Created != s.want.Created {
			t.Errorf("%s: got %+v %v, want %+v %v", s.name, got, err, s.want, s.err)
		}
		if n := stored(); n != s.stored {
			t.Errorf("%s: %d things are stored, want %d", s.name, n, s.stored)
		}
	}
}
