// Command decide measures decisions with real backends, through the engine but
// without a server in front.
//
//	decide -target B04 -redis ADDRESS     round trips for four limits at once
//	decide -target B05 -postgres DSN      strict decisions a second
//
// Add -machine and -topology to write an accepted result.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"time"

	"github.com/Siddhesh-source/aegis/internal/bound"
	"github.com/Siddhesh-source/aegis/internal/decision"
	"github.com/Siddhesh-source/aegis/internal/evidence"
	"github.com/Siddhesh-source/aegis/internal/load"
	"github.com/Siddhesh-source/aegis/internal/policy"
	"github.com/Siddhesh-source/aegis/internal/storage"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := run(ctx); err != nil {
		fmt.Fprintln(os.Stderr, "decide:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context) error {
	target := flag.String("target", "", "B04 or B05")
	redis := flag.String("redis", "127.0.0.1:6379", "a Redis for B04")
	dsn := flag.String("postgres", "", "a PostgreSQL with a synchronous standby for B05")
	rate := flag.Int("rate", 1500, "decisions a second for B05")
	length := flag.Duration("for", 15*time.Second, "length of one run of B05")
	machine := flag.String("machine", "", "CPU, cores, memory, system")
	topology := flag.String("topology", "", "what runs where")
	flag.Parse()

	var commit string
	if *machine != "" && *topology != "" {
		var err error
		if commit, err = evidence.Commit(); err != nil {
			return err
		}
	}
	res := evidence.Result{Target: *target, Commit: commit, Machine: *machine, Topology: *topology}
	var raw any
	var err error
	switch *target {
	case "B04":
		res.Runs, raw, err = roundTrips(ctx, *redis)
	case "B05":
		res.Offered = float64(*rate)
		res.Runs, raw, err = strictThroughput(ctx, *dsn, *rate, *length)
	default:
		return errors.New("choose -target B04 or -target B05")
	}
	if err != nil {
		return err
	}
	if commit == "" {
		return evidence.Write(os.Stdout, raw)
	}
	for i := range os.Args[1:] {
		if os.Args[i+1] == *dsn { // may hold a password
			os.Args[i+1] = "DSN"
		}
	}
	res.Command = "go run ./cmd/decide " + strings.Join(os.Args[1:], " ")
	return evidence.Save(res, raw)
}

func compile(text string, b storage.Backend) (*decision.Engine, error) {
	s, err := policy.Parse(strings.NewReader(text))
	if err != nil {
		return nil, err
	}
	c, problems := policy.Compile(s, decision.Offers(b), []byte("only for measuring, not a secret!"))
	if len(problems) > 0 {
		return nil, fmt.Errorf("policies: %v", problems)
	}
	return decision.New(c, b), nil
}

// roundTrips counts on the wire: a round trip begins when the client sends
// something after it has received something.
func roundTrips(ctx context.Context, addr string) ([]float64, any, error) {
	const policies = `{"namespace":"b04","policies":[
		{"id":"tenant","match":{"tenant":"*"},"partition":"tenant","algorithm":{"type":"gcra","limit":1000000,"window":"1h","burst":1000000},
		 "profile":"standard","accounting":"atomic","on_failure":{"mode":"closed"}},
		{"id":"user","match":{"tenant":"*","user":"*"},"partition":"tenant","algorithm":{"type":"token_bucket","limit":1000,"window":"1h","burst":1000},
		 "profile":"standard","accounting":"atomic","on_failure":{"mode":"closed"}},
		{"id":"route","match":{"tenant":"*","route":"*"},"partition":"tenant","algorithm":{"type":"sliding_window_counter","limit":100000,"window":"1h"},
		 "profile":"standard","accounting":"atomic","on_failure":{"mode":"closed"}},
		{"id":"user-route","match":{"tenant":"*","user":"*","route":"*"},"partition":"tenant","algorithm":{"type":"fixed_window","limit":1000,"window":"1h"},
		 "profile":"standard","accounting":"atomic","on_failure":{"mode":"closed"}}]}`
	wire, err := listen(ctx, addr)
	if err != nil {
		return nil, nil, err
	}
	defer wire.close()
	b, err := storage.OpenRedis(ctx, storage.RedisOptions{Addrs: []string{wire.addr()}, Pool: 1, Timeout: 2 * time.Second})
	if err != nil {
		return nil, nil, err
	}
	defer b.Close()
	e, err := compile(policies, b)
	if err != nil {
		return nil, nil, err
	}
	ask := func(i int) error {
		d, err := e.Decide(ctx, decision.Request{Cost: 1, ID: fmt.Sprintf("%d-%d", time.Now().UnixNano(), i),
			Descriptors: map[string]string{"tenant": fmt.Sprint(i % 100), "user": fmt.Sprint(i % 1000), "route": fmt.Sprint(i % 10)}})
		if err == nil && len(d.Limits) != 4 {
			err = fmt.Errorf("%d limits instead of 4", len(d.Limits))
		}
		return err
	}
	const decisions = 10_000
	var runs []float64
	var raw []any
	for range 3 {
		if err := ask(0); err != nil { // the script is known from here on
			return nil, nil, err
		}
		before := wire.trips.Load()
		for i := range decisions {
			if err := ask(i); err != nil {
				return nil, nil, err
			}
		}
		n := wire.trips.Load() - before
		runs = append(runs, float64(n)/decisions)
		raw = append(raw, map[string]any{"decisions": decisions, "limits": 4, "round_trips": n})
	}
	return runs, raw, nil
}

func strictThroughput(ctx context.Context, dsn string, rate int, length time.Duration) ([]float64, any, error) {
	const keys, burst, perMinute = 10_000, 10, 6
	policies := fmt.Sprintf(`{"namespace":"b05","policies":[{"id":"user","match":{"user":"*"},
		"algorithm":{"type":"gcra","limit":%d,"window":"1m","burst":%d},"profile":"strict","accounting":"atomic","on_failure":{"mode":"closed"}}]}`, perMinute, burst)
	if err := storage.InstallPostgres(ctx, dsn); err != nil {
		return nil, nil, err
	}
	b, err := storage.OpenPostgres(ctx, storage.PostgresOptions{DSN: dsn, Pool: 64, Timeout: 5 * time.Second})
	if err != nil {
		return nil, nil, err
	}
	defer b.Close()
	e, err := compile(policies, b)
	if err != nil {
		return nil, nil, err
	}
	run := fmt.Sprint(time.Now().UnixNano()) // fresh keys for each measurement
	send := func(ctx context.Context, i int) (load.Answer, error) {
		key := fmt.Sprintf("%s-%d", run, i%keys)
		d, err := e.Decide(ctx, decision.Request{Cost: 1, Descriptors: map[string]string{"user": key}})
		if err != nil {
			return load.Answer{}, err
		}
		return load.Answer{Key: key, Admitted: d.Allowed, At: d.Limits[0].At.UnixMicro(), Cost: 1}, nil
	}
	plan := load.Plan{Rate: rate, Duration: length, Workers: 256, Timeout: 5 * time.Second}
	warm := plan
	warm.Duration = 7 * time.Second // every key exists and every connection is open
	if _, err := load.Run(ctx, warm, nil, send); err != nil {
		return nil, nil, err
	}
	var runs []float64
	var raw []load.Report
	for range 3 {
		r, err := load.Run(ctx, plan, bound.Rate{Burst: burst, Interval: 60 * 1e6 / perMinute}, send)
		if err != nil {
			return nil, nil, err
		}
		if len(r.Violations) > 0 {
			return nil, nil, fmt.Errorf("the limit was exceeded, so the rate means nothing: %v", r.Violations[:1])
		}
		if r.Failed > 0 {
			return nil, nil, fmt.Errorf("%d of %d decisions failed", r.Failed, r.Sent)
		}
		if err := evidence.Write(os.Stdout, r); err != nil {
			return nil, nil, err
		}
		runs, raw = append(runs, r.Achieved), append(raw, r)
	}
	return runs, raw, nil
}
