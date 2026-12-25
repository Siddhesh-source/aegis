package decision

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/Siddhesh-source/aegis/internal/algorithm"
	"github.com/Siddhesh-source/aegis/internal/policy"
	"github.com/Siddhesh-source/aegis/internal/storage"
	"github.com/Siddhesh-source/aegis/internal/testenv"
)

func open(t *testing.T, o storage.RedisOptions) *storage.Redis {
	t.Helper()
	if o.Timeout == 0 {
		o.Timeout = 2 * time.Second
	}
	o.Pool = 50
	r, err := storage.OpenRedis(t.Context(), o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { r.Close() })
	return r
}

// one is a policy for the descriptors in match, with n requests an hour.
func one(id, match, partition, accounting string, n int) string {
	return fmt.Sprintf(`{"id":%q,"match":%s,"partition":%q,"algorithm":{"type":"sliding_window_log","limit":%d,"window":"1h"},
		"profile":"standard","accounting":%q,"on_failure":{"mode":"closed"}}`, id, match, partition, n, accounting)
}

func engine(t *testing.T, namespace string, b storage.Backend, policies ...string) *Engine {
	t.Helper()
	s, err := policy.Parse(strings.NewReader(`{"namespace":"` + namespace + `","policies":[` + strings.Join(policies, ",") + `]}`))
	if err != nil {
		t.Fatal(err)
	}
	c, problems := policy.Compile(s, Offers(b), []byte("0123456789abcdef0123456789abcdef"))
	if len(problems) > 0 {
		t.Fatal(problems)
	}
	return New(c, b)
}

func decide(t *testing.T, e *Engine, r Request) Decision {
	t.Helper()
	if r.Cost == 0 {
		r.Cost = 1
	}
	d, err := e.Decide(t.Context(), r)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func remaining(d Decision) (n []int64) {
	for _, l := range d.Limits {
		n = append(n, l.Remaining)
	}
	return n
}

// The same behaviour on one Redis, where all limits are one step, and on a
// cluster, where each partition is a step of its own (scenario A04).
func TestSeveralLimits(t *testing.T) {
	t.Parallel()
	for name, start := range map[string]func(*testing.T) *storage.Redis{
		"single": func(t *testing.T) *storage.Redis {
			return open(t, storage.RedisOptions{Addrs: []string{testenv.Redis(t).Addr}})
		},
		"cluster": func(t *testing.T) *storage.Redis {
			return open(t, storage.RedisOptions{Addrs: testenv.RedisCluster(t), Cluster: true})
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			b := start(t)
			e := engine(t, "four", b,
				one("everyone", `{}`, "", "compensated", 100),
				one("tenant", `{"tenant":"*"}`, "tenant", "compensated", 50),
				one("user", `{"user":"*"}`, "user", "compensated", 3),
				one("tenant-user", `{"tenant":"*","user":"*"}`, "tenant", "compensated", 20))
			ask := Request{Descriptors: map[string]string{"tenant": "t", "user": "u"}}
			for range 3 {
				if d := decide(t, e, ask); !d.Allowed || d.Reason != WithinQuota {
					t.Fatalf("got %+v", d)
				}
			}
			for range 5 {
				if d := decide(t, e, ask); d.Allowed || d.Reason != QuotaExceeded || d.Limits[2].Allowed || d.Limits[2].Retry <= 0 {
					t.Fatalf("got %+v", d)
				}
			}
			// The five refusals left the other three unchanged.
			ask.Descriptors["user"] = "v"
			if d := decide(t, e, ask); !d.Allowed || fmt.Sprint(remaining(d)) != "[96 46 2 19]" {
				t.Errorf("after three requests, five refusals and one more: %+v", d)
			}

			// Many at once: nobody gets more than the smallest limit, and all
			// that was given back is there again.
			e = engine(t, "many", b, one("everyone", `{}`, "", "compensated", 100), one("user", `{"user":"*"}`, "user", "compensated", 10))
			var allowed atomic.Int64
			var wg sync.WaitGroup
			for i := range 200 {
				wg.Go(func() {
					d, err := e.Decide(t.Context(), Request{Cost: 1, Descriptors: map[string]string{"user": fmt.Sprint(i % 4)}})
					if err != nil {
						t.Error(err)
					}
					if d.Allowed {
						allowed.Add(1)
					}
				})
			}
			wg.Wait()
			// In a cluster, a request can be refused for quota that comes back a
			// moment later. So 40 is the most, and what is left must fit.
			if n := allowed.Load(); n > 40 || name == "single" && n != 40 {
				t.Errorf("%d allowed, at most 4 users with 10 each", n)
			}
			if d := decide(t, e, Request{Descriptors: map[string]string{"user": "new"}}); d.Limits[0].Remaining != 100-allowed.Load()-1 {
				t.Errorf("%d were allowed, and %d of 100 remain", allowed.Load()+1, d.Limits[0].Remaining)
			}
		})
	}
}

// A strict quota and a standard limit in one request. They count in different
// databases, so a refusal by one is given back in the other.
func TestTwoBackends(t *testing.T) {
	t.Parallel()
	pair := testenv.PostgresPair(t)
	if err := storage.InstallPostgres(t.Context(), pair.DSN()); err != nil {
		t.Fatal(err)
	}
	quota, err := storage.OpenPostgres(t.Context(), storage.PostgresOptions{DSN: pair.DSN(), Pool: 10, Timeout: 2 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { quota.Close() })
	fast := open(t, storage.RedisOptions{Addrs: []string{testenv.Redis(t).Addr}})
	strict := strings.Replace(one("quota", `{"tenant":"*"}`, "", "compensated", 5), `"standard"`, `"strict"`, 1)
	set := `{"namespace":"two","policies":[` + strict + "," + one("user", `{"user":"*"}`, "", "compensated", 2) + `]}`
	s, err := policy.Parse(strings.NewReader(set))
	if err != nil {
		t.Fatal(err)
	}
	c, problems := policy.Compile(s, Offers(quota, fast), []byte("0123456789abcdef0123456789abcdef"))
	if len(problems) > 0 {
		t.Fatal(problems)
	}
	e := New(c, quota, fast)
	ask := func(user string) Decision {
		return decide(t, e, Request{Descriptors: map[string]string{"tenant": "t", "user": user}})
	}
	for i, want := range []string{"[4 1]", "[3 0]"} {
		if d := ask("a"); !d.Allowed || fmt.Sprint(remaining(d)) != want {
			t.Errorf("request %d: %+v", i, d)
		}
	}
	for range 3 {
		if d := ask("a"); d.Allowed {
			t.Errorf("the user has nothing left: %+v", d)
		}
	}
	if d := ask("b"); !d.Allowed || fmt.Sprint(remaining(d)) != "[2 1]" {
		t.Errorf("three refusals used up the quota: %+v", d)
	}

	// Without the strict backend there is no decision, and Redis gets its count back.
	pair.StopStandby(t)
	ctx, cancel := context.WithTimeout(t.Context(), 500*time.Millisecond)
	defer cancel()
	if d, err := e.Decide(ctx, Request{Cost: 1, Descriptors: map[string]string{"tenant": "t", "user": "c"}}); err == nil {
		t.Errorf("a decision without the strict backend: %+v", d)
	}
	pair.StartStandby(t)
	if d := ask("c"); !d.Allowed || d.Limits[1].Remaining != 1 {
		t.Errorf("the failed request still counts in Redis: %+v", d)
	}
}

func TestReasons(t *testing.T) {
	t.Parallel()
	b := open(t, storage.RedisOptions{Addrs: []string{testenv.Redis(t).Addr}})
	exempt := strings.Replace(one("user", `{"user":"*"}`, "", "atomic", 1), `"profile"`, `"rules":[{"name":"robot","credential":"robot","exempt":true}],"profile"`, 1)
	e := engine(t, "reasons", b, exempt)
	user := map[string]string{"user": "u"}
	for _, c := range []struct {
		r       Request
		reason  Reason
		allowed bool
	}{
		{Request{Descriptors: map[string]string{"x": "y"}}, NoPolicy, true},
		{Request{Descriptors: user}, WithinQuota, true},
		{Request{Descriptors: user}, QuotaExceeded, false},
		{Request{Descriptors: user, Credential: "robot"}, Exempt, true},
		{Request{Descriptors: map[string]string{"user": "u", "credential": "robot"}}, QuotaExceeded, false},
	} {
		if d := decide(t, e, c.r); d.Reason != c.reason || d.Allowed != c.allowed {
			t.Errorf("%+v: got %+v", c.r, d)
		}
	}
	for name, r := range map[string]Request{
		"no cost": {Descriptors: user}, "large cost": {Descriptors: user, Cost: 2}, "long ID": {Descriptors: user, Cost: 1, ID: strings.Repeat("x", MaxID+1)},
	} {
		if _, err := e.Decide(t.Context(), r); !errors.Is(err, policy.ErrInvalid) && !errors.Is(err, algorithm.ErrInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// If Redis loses everything, each key gets one fresh limit, and a request ID
// is new again. Nothing more, and docs/CONSISTENCY.md says so.
func TestLostState(t *testing.T) {
	t.Parallel()
	server := testenv.Redis(t)
	b := open(t, storage.RedisOptions{Addrs: []string{server.Addr}})
	e := engine(t, "gone", b, one("user", `{"user":"*"}`, "", "atomic", 5))
	rdb := redis.NewClient(&redis.Options{Addr: server.Addr})
	defer rdb.Close()
	admitted := func() (n int) {
		for i := range 20 {
			if decide(t, e, Request{ID: fmt.Sprint(i), Descriptors: map[string]string{"user": "u"}}).Allowed {
				n++
			}
		}
		return n
	}
	if n := admitted(); n != 5 {
		t.Fatalf("%d admitted", n)
	}
	if err := rdb.FlushAll(t.Context()).Err(); err != nil {
		t.Fatal(err)
	}
	if n := admitted(); n != 5 {
		t.Errorf("%d admitted after Redis lost everything, instead of one fresh limit of 5", n)
	}
}

// Scenario A03: the answer is lost after Redis has counted.
func TestLostAnswers(t *testing.T) {
	t.Parallel()
	server := testenv.Redis(t)
	b := open(t, storage.RedisOptions{Addrs: []string{server.Addr}})
	e := engine(t, "lost", b, one("user", `{"user":"*"}`, "", "atomic", 10))
	ask := Request{ID: "one", Cost: 2, Descriptors: map[string]string{"user": "u"}}
	decide(t, e, Request{Cost: 1, Descriptors: map[string]string{"user": "warm"}})

	server.Slow(t, 500*time.Millisecond)
	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	if d, err := e.Decide(ctx, ask); err == nil {
		t.Fatalf("an answer in time: %+v", d)
	}
	server.Slow(t, 0)
	if d := decide(t, e, ask); !d.Allowed || !d.Repeated || d.Limits[0].Remaining != 8 {
		t.Errorf("the same ID again: %+v", d)
	}
	if d := decide(t, e, Request{Descriptors: ask.Descriptors}); d.Limits[0].Remaining != 7 {
		t.Errorf("the lost request counted more than once: %+v", d)
	}
	for name, change := range map[string]func(*Request){
		"cost": func(r *Request) { r.Cost = 1 }, "descriptors": func(r *Request) { r.Descriptors = map[string]string{"user": "other"} },
	} {
		other := ask
		change(&other)
		if _, err := e.Decide(t.Context(), other); !errors.Is(err, algorithm.ErrConflict) {
			t.Errorf("the same ID with another %s: %v", name, err)
		}
	}
}

func TestUnsafeRedisIsRefused(t *testing.T) {
	t.Parallel()
	addr := testenv.Redis(t).Addr
	rdb := redis.NewClient(&redis.Options{Addr: addr})
	defer rdb.Close()
	if err := rdb.ConfigSet(t.Context(), "maxmemory-policy", "allkeys-lru").Err(); err != nil {
		t.Fatal(err)
	}
	if _, err := storage.OpenRedis(t.Context(), storage.RedisOptions{Addrs: []string{addr}, Pool: 1, Timeout: time.Second}); !errors.Is(err, storage.ErrUnsafe) {
		t.Errorf("a Redis that evicts: %v", err)
	}
}
