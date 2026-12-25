package testenv

import (
	"context"
	"errors"
	"net"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/redis/go-redis/v9"
)

func TestRedisCanBeBroken(t *testing.T) {
	t.Parallel()
	b := Redis(t)
	rdb := redis.NewClient(&redis.Options{Addr: b.Addr, MaxRetries: -1, ReadTimeout: time.Second, DialTimeout: time.Second})
	defer rdb.Close()
	breakIt(t, b, func(ctx context.Context) (time.Time, error) {
		// In a script, as Aegis reads the time.
		got, err := rdb.Eval(ctx, "return redis.call('TIME')[1]", nil).Int64()
		return time.Unix(got, 0), err
	})
}

func TestPostgresCanBeBroken(t *testing.T) {
	t.Parallel()
	b := Postgres(t)
	breakIt(t, b, func(ctx context.Context) (now time.Time, err error) {
		ctx, cancel := context.WithTimeout(ctx, time.Second)
		defer cancel()
		c, err := pgx.Connect(ctx, b.DSN())
		if err != nil {
			return now, err
		}
		defer c.Close(context.Background())
		return now, c.QueryRow(ctx, "SELECT clock_timestamp()").Scan(&now)
	})
}

// breakIt tries every fault and checks that it does what it says, and ends.
func breakIt(t *testing.T, b *Backend, ask func(context.Context) (time.Time, error)) {
	t.Helper()
	works := func(after string, shift time.Duration) time.Duration {
		t.Helper()
		start := time.Now()
		now, err := ask(t.Context())
		if err != nil {
			t.Fatalf("%s: %v", after, err)
		}
		if off := now.Sub(time.Now().Add(shift)).Abs(); off > 5*time.Second {
			t.Errorf("%s: the clock is off by %v", after, off)
		}
		return time.Since(start)
	}
	timesOut := func(during string) {
		t.Helper()
		_, err := ask(t.Context())
		var slow net.Error
		if !errors.Is(err, context.DeadlineExceeded) && (!errors.As(err, &slow) || !slow.Timeout()) {
			t.Errorf("%s: got %v, not a timeout", during, err)
		}
	}
	works("at the start", 0)

	b.Slow(t, 150*time.Millisecond)
	if took := works("slow", 0); took < 150*time.Millisecond {
		t.Errorf("slow answer after %v", took)
	}
	b.Slow(t, 3*time.Second)
	timesOut("very slow")
	b.Slow(t, 0)
	works("fast again", 0)

	b.Cut(t)
	if _, err := ask(t.Context()); err == nil {
		t.Error("an answer over a cut line")
	}
	b.Join(t)
	works("joined", 0)

	b.Freeze(t)
	timesOut("frozen")
	b.Thaw(t)
	works("thawed", 0)

	for _, shift := range []time.Duration{time.Hour, -time.Hour, 0} {
		b.ShiftClock(t, shift)
		works("clock shifted by "+shift.String(), shift)
	}
}

func TestRedisCluster(t *testing.T) {
	t.Parallel()
	rdb := redis.NewClusterClient(&redis.ClusterOptions{Addrs: RedisCluster(t)})
	defer rdb.Close()
	const both = "redis.call('SET', KEYS[1], 1); redis.call('SET', KEYS[2], 1); return 1"
	if err := rdb.Eval(t.Context(), both, []string{"{a}1", "{a}2"}).Err(); err != nil {
		t.Errorf("one slot: %v", err)
	}
	if err := rdb.Eval(t.Context(), both, []string{"{a}1", "{b}1"}).Err(); err == nil {
		t.Error("two slots in one script: no error")
	}
	primaries := map[string]bool{}
	for _, key := range []string{"a", "b", "c", "d", "e", "f", "g", "h"} {
		c, err := rdb.MasterForKey(t.Context(), key)
		if err != nil {
			t.Fatal(err)
		}
		primaries[c.Options().Addr] = true
	}
	if len(primaries) != 3 {
		t.Errorf("keys are on %d primaries", len(primaries))
	}
}

// Without Docker, the tests must fail. Skipping would look like success.
//
// The library finds Docker in several ways. No server speaks this version, so
// none of them works.
func TestMissingDockerFails(t *testing.T) {
	if os.Getenv("AEGIS_WITHOUT_DOCKER") != "" {
		Redis(t)
		return
	}
	t.Parallel()
	test := exec.Command(os.Args[0], "-test.run", "^TestMissingDockerFails$", "-test.v", "-test.timeout", "60s")
	test.Env = append(os.Environ(), "AEGIS_WITHOUT_DOCKER=1", "DOCKER_API_VERSION=9.99")
	out, err := test.CombinedOutput()
	if err == nil || !strings.Contains(string(out), "--- FAIL: TestMissingDockerFails") {
		t.Errorf("got %v:\n%s", err, out)
	}
}
