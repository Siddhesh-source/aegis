package algorithm_test

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"math/rand/v2"
	"net"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/Siddhesh-source/aegis/internal/algorithm"
	"github.com/Siddhesh-source/aegis/internal/algorithm/replay"
	"github.com/Siddhesh-source/aegis/internal/testenv"
)

func connect(t *testing.T, addr string) *redis.Client {
	t.Helper()
	rdb := redis.NewClient(&redis.Options{Addr: addr, MaxRetries: -1, PoolSize: 100, ReadTimeout: 10 * time.Second, PoolTimeout: 30 * time.Second})
	t.Cleanup(func() { rdb.Close() })
	return rdb
}

// A longer period than any test takes, so that nothing comes back meanwhile.
func hourly(kind algorithm.Kind, n int64) algorithm.Limit {
	l := algorithm.Limit{Kind: kind, Count: n, Period: 3600 * 1e6}
	switch kind {
	case algorithm.TokenBucket, algorithm.LeakyBucket, algorithm.GCRA:
		l.Count, l.Burst = 1, n
	case algorithm.FixedWindow, algorithm.SlidingCounter:
		l.Period = algorithm.MaxPeriod
	}
	return l
}

var scripts = algorithm.NewScripts("")

func one(key string, l algorithm.Limit, cost int64) algorithm.Request {
	return algorithm.Request{Counts: []algorithm.Count{{Key: key, Limit: l}}, Cost: cost}
}

func take(t *testing.T, rdb *redis.Client, key string, l algorithm.Limit, cost int64) algorithm.Decision {
	t.Helper()
	d, err := scripts.Decide(t.Context(), rdb, one(key, l, cost))
	if err != nil {
		t.Fatal(err)
	}
	return d.Limits[0]
}

func each(t *testing.T, test func(*testing.T, algorithm.Kind)) {
	t.Helper()
	for _, kind := range algorithm.Kinds {
		t.Run(string(kind), func(t *testing.T) {
			t.Parallel()
			test(t, kind)
		})
	}
}

func TestOnRedis(t *testing.T) {
	t.Parallel()
	rdb := connect(t, testenv.Redis(t).Addr)

	t.Run("ScriptsMatchTheirModels", func(t *testing.T) {
		seed := rand.Uint64()
		for _, kind := range algorithm.Kinds {
			res, err := replay.Run(t.Context(), replay.OnRedis(rdb), "replay:"+string(kind), kind, 30_000, seed)
			if err != nil || res.Mismatches > 0 {
				t.Errorf("seed %d, %s: %d mismatches, %v\n%s", seed, kind, res.Mismatches, err, res.First)
			}
			if res.Allowed < res.Steps/20 || res.Allowed > res.Steps*19/20 {
				t.Errorf("%s: %d of %d allowed prove little", kind, res.Allowed, res.Steps)
			}
		}
	})

	t.Run("SeveralLimitsMatchTheirModels", func(t *testing.T) {
		seed := rand.Uint64()
		res, err := replay.Together(t.Context(), replay.OnRedis(rdb), "together", 100_000, seed)
		if err != nil || res.Mismatches > 0 {
			t.Errorf("seed %d: %d mismatches, %v\n%s", seed, res.Mismatches, err, res.First)
		}
		if res.Allowed < res.Steps/20 || res.Allowed > res.Steps*19/20 {
			t.Errorf("%d of %d allowed prove little", res.Allowed, res.Steps)
		}
	})

	// Near the largest exact number, a sum of two is no longer exact.
	t.Run("LargestNumbersOnRedis", func(t *testing.T) {
		const day, prime = 24 * 3600 * 1e6, algorithm.MaxCount - 87
		for _, kind := range []algorithm.Kind{algorithm.TokenBucket, algorithm.LeakyBucket} {
			for _, count := range []int64{prime, 7, 11, 13} {
				l := algorithm.Limit{Kind: kind, Count: count, Period: day, Burst: 104_000}
				if l.Validate() != nil {
					l.Burst = 12_000 * count
				}
				var m algorithm.Model
				for step := range int64(300) {
					now := int64(1e15) + step*7
					cost := l.Burst - step%7
					want, err := m.Take(l, cost, now)
					if err != nil {
						t.Fatal(err)
					}
					got, err := replay.Take(t.Context(), rdb, fmt.Sprintf("{%s%d}", kind, count), l, cost, now)
					if err != nil || got != want {
						t.Fatalf("%+v cost %d, step %d: script %+v, model %+v, %v", l, cost, step, got, want, err)
					}
				}
			}
		}
	})

	// Scenario A01, for every algorithm.
	t.Run("ConcurrentRequests", func(t *testing.T) {
		each(t, func(t *testing.T, kind algorithm.Kind) {
			l := hourly(kind, 100)
			for round := range 100 {
				key := "{" + string(kind) + strconv.Itoa(round) + "}"
				var allowed atomic.Int64
				var wg sync.WaitGroup
				start := make(chan struct{})
				for range 1000 {
					wg.Go(func() {
						<-start
						d, err := scripts.Decide(t.Context(), rdb, one(key, l, 1))
						if err != nil {
							t.Error(err)
						}
						if d.Allowed {
							allowed.Add(1)
						}
					})
				}
				close(start)
				wg.Wait()
				if allowed.Load() != 100 {
					t.Fatalf("%s, round %d: %d of 1000 allowed, want 100", kind, round, allowed.Load())
				}
			}
		})
	})

	t.Run("StateExpires", func(t *testing.T) {
		each(t, func(t *testing.T, kind algorithm.Kind) {
			l := algorithm.Limit{Kind: kind, Count: 10, Period: 10_000}
			if hourly(kind, 1).Burst > 0 {
				l.Burst = 10
			}
			key := "{expiry}" + string(kind)
			d := take(t, rdb, key, l, 5)
			name := key + ":" + l.Tag()
			left, err := rdb.PTTL(t.Context(), name).Result()
			// It lives until it equals no state, and one second more.
			if most := time.Duration(d.Reset)*time.Microsecond + 1001*time.Millisecond; err != nil || left > most || left < most-500*time.Millisecond {
				t.Errorf("%s: lives for %v, want %v, %v", kind, left, most, err)
			}
			long := hourly(kind, 3)
			d = take(t, rdb, key+"long", long, 1)
			if left := rdb.PTTL(t.Context(), key+"long:"+long.Tag()).Val(); left < time.Duration(d.Reset)*time.Microsecond-time.Minute {
				t.Errorf("%s: lives for %v, but counts for %v", kind, left, time.Duration(d.Reset)*time.Microsecond)
			}
			deadline := time.Now().Add(10 * time.Second)
			for rdb.Exists(t.Context(), name).Val() != 0 {
				if time.Now().After(deadline) {
					t.Fatalf("%s: the state is still there", kind)
				}
			}
			if d := take(t, rdb, key, l, 10); !d.Allowed {
				t.Errorf("%s: not fresh after its expiry: %+v", kind, d)
			}
		})
	})

	t.Run("LostScriptsAreSentAgain", func(t *testing.T) {
		for _, kind := range algorithm.Kinds {
			key := "{lost}" + string(kind)
			take(t, rdb, key, hourly(kind, 2), 1)
			if err := rdb.ScriptFlush(t.Context()).Err(); err != nil {
				t.Fatal(err)
			}
			if d := take(t, rdb, key, hourly(kind, 2), 1); !d.Allowed || d.Remaining != 0 {
				t.Errorf("%s: %+v", kind, d)
			}
		}
	})
}

// Scenario A13: a clock that is set back or is skewed creates no quota.
func TestShiftedClock(t *testing.T) {
	t.Parallel()
	b := testenv.Redis(t)
	rdb := connect(t, b.Addr)
	for _, kind := range algorithm.Kinds {
		take(t, rdb, string(kind), hourly(kind, 3), 3)
	}
	for _, shift := range []time.Duration{-time.Second, -30 * time.Minute, -48 * time.Hour, 0} {
		b.ShiftClock(t, shift)
		for _, kind := range algorithm.Kinds {
			if d := take(t, rdb, string(kind), hourly(kind, 3), 1); d.Allowed {
				t.Errorf("%s: the clock went back by %v and a full limit allowed a request", kind, shift)
			}
		}
	}

	// Redis two months ahead of this machine: the script asks for other edges.
	month := algorithm.Limit{Kind: algorithm.FixedWindow, Count: 1, Calendar: algorithm.Month, Zone: time.UTC}
	b.ShiftClock(t, 62*24*time.Hour)
	d := take(t, rdb, "month", month, 1)
	if ahead := time.Until(time.UnixMicro(d.At)); !d.Allowed || ahead < 61*24*time.Hour {
		t.Errorf("a clock far ahead: %+v", d)
	}
	b.ShiftClock(t, 0)
	if d := take(t, rdb, "month", month, 1); d.Allowed {
		t.Error("the clock went back and a used month allowed a request")
	}
}

// The log never keeps more than it may.
func TestLogIsBounded(t *testing.T) {
	t.Parallel()
	rdb := connect(t, testenv.Redis(t).Addr)
	l := algorithm.Limit{Kind: algorithm.SlidingLog, Count: 300, Period: 20_000}
	for i := range 6000 {
		take(t, rdb, "log", l, 1)
		if n := rdb.ZCard(t.Context(), "log:"+l.Tag()).Val(); n > 2*l.Count {
			t.Fatalf("%d entries after %d requests, for a limit of %d", n, i, l.Count)
		}
	}
}

// deaf is a connection that loses the answers to scripts while lose is set.
// The server has run them.
type deaf struct {
	net.Conn
	lose *atomic.Bool
	sent atomic.Bool
}

func (d *deaf) Write(b []byte) (int, error) {
	if d.lose.Load() && bytes.Contains(b, []byte("evalsha")) {
		d.sent.Store(true)
	}
	return d.Conn.Write(b)
}

func (d *deaf) Read(b []byte) (int, error) {
	n, err := d.Conn.Read(b)
	if err == nil && d.sent.Load() {
		return 0, io.EOF
	}
	return n, err
}

// The client of a cluster repeats a command after a lost answer, unless it is
// told not to. Then the request would count twice.
func TestLostAnswerCountsOnce(t *testing.T) {
	t.Parallel()
	var lose atomic.Bool
	rdb := redis.NewClusterClient(&redis.ClusterOptions{Addrs: testenv.RedisCluster(t), MaxRetries: -1,
		Dialer: func(ctx context.Context, network, addr string) (net.Conn, error) {
			c, err := (&net.Dialer{}).DialContext(ctx, network, addr)
			return &deaf{Conn: c, lose: &lose}, err
		}})
	defer rdb.Close()
	ask := one("key", hourly(algorithm.GCRA, 100), 1)
	if _, err := scripts.Decide(t.Context(), rdb, ask); err != nil {
		t.Fatal(err)
	}
	lose.Store(true)
	if a, err := scripts.Decide(t.Context(), rdb, ask); err == nil {
		t.Fatalf("the answer was not lost: %+v", a)
	}
	lose.Store(false)
	a, err := scripts.Decide(t.Context(), rdb, ask)
	if err != nil || a.Limits[0].Remaining != 97 {
		t.Errorf("after three requests, %+v, %v", a, err)
	}
}
