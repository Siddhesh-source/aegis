// Command state measures the algorithms themselves, without a server.
//
//	state -target B02   steps where a script and its model disagree
//	state -target B03   bytes of Redis for one active key
//	state -errors       how wrong the sliding window counter is
//
// B02 and B03 need an empty Redis of their own (-redis). Add -machine and
// -topology to write an accepted result.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/Siddhesh-source/aegis/internal/algorithm"
	"github.com/Siddhesh-source/aegis/internal/algorithm/replay"
	"github.com/Siddhesh-source/aegis/internal/evidence"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := run(ctx); err != nil {
		fmt.Fprintln(os.Stderr, "state:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context) error {
	target := flag.String("target", "", "B02 or B03")
	study := flag.Bool("errors", false, "study the sliding window counter")
	addr := flag.String("redis", "127.0.0.1:6379", "an empty Redis")
	size := flag.Int("n", 1_000_000, "steps for each algorithm, or keys")
	seed := flag.Uint64("seed", 0, "repeat a run of B02")
	machine := flag.String("machine", "", "CPU, cores, memory, system")
	topology := flag.String("topology", "", "what runs where")
	flag.Parse()

	if *study {
		s := studySlidingCounter()
		return errors.Join(evidence.Write(os.Stdout, s), evidence.SaveRaw("sliding-counter-error", s))
	}
	measure := map[string]func(context.Context, *redis.Client, int, int, uint64) (float64, any, error){"B02": mismatches, "B03": bytesPerKey}[*target]
	if measure == nil {
		return errors.New("choose -target B02, -target B03 or -errors")
	}
	var commit string
	if *machine != "" && *topology != "" {
		if *seed != 0 {
			return errors.New("an accepted result needs fresh seeds")
		}
		var err error
		if commit, err = evidence.Commit(); err != nil {
			return err
		}
	}

	rdb := redis.NewClient(&redis.Options{Addr: *addr, MaxRetries: -1, PoolSize: 64, ReadTimeout: 30 * time.Second})
	defer rdb.Close()
	if n, err := rdb.DBSize(ctx).Result(); err != nil || n > 0 {
		return errors.Join(err, fmt.Errorf("this Redis has %d keys, and it would be emptied", n))
	}
	var runs []float64
	var raw []any
	times := 3
	if *seed != 0 {
		times = 1
	}
	for i := range times {
		value, detail, err := measure(ctx, rdb, *size, i, *seed)
		if err != nil {
			return err
		}
		fmt.Println(*target, "run", i+1, value)
		runs, raw = append(runs, value), append(raw, detail)
		if err := rdb.FlushDB(ctx).Err(); err != nil { // it was empty, so all keys are ours
			return err
		}
	}
	if commit == "" {
		return evidence.Write(os.Stdout, raw)
	}
	return evidence.Save(evidence.Result{Target: *target, Commit: commit, Machine: *machine, Topology: *topology,
		Command: "go run ./cmd/state " + strings.Join(os.Args[1:], " "), Runs: runs}, raw)
}

func mismatches(ctx context.Context, rdb *redis.Client, steps, run int, seed uint64) (float64, any, error) {
	if seed == 0 {
		seed = uint64(time.Now().UnixNano())
	}
	results := map[algorithm.Kind]replay.Result{}
	var mu sync.Mutex
	var wg sync.WaitGroup
	var failed error
	total := 0.0
	for _, kind := range algorithm.Kinds {
		wg.Go(func() {
			res, err := replay.Run(ctx, replay.OnRedis(rdb), fmt.Sprint(kind, run), kind, steps, seed)
			mu.Lock()
			defer mu.Unlock()
			results[kind] = res
			failed = errors.Join(failed, err)
			total += float64(res.Mismatches)
		})
	}
	wg.Wait()
	return total, map[string]any{"seed": seed, "algorithms": results}, failed
}

func bytesPerKey(ctx context.Context, rdb *redis.Client, keys, run int, _ uint64) (float64, any, error) {
	// Nobody is back to a full burst before the measurement ends.
	limit := algorithm.Limit{Kind: algorithm.GCRA, Count: 1, Period: 3600 * 1e6, Burst: 10}
	scripts := algorithm.NewScripts("")
	before, err := usedMemory(ctx, rdb)
	if err != nil {
		return 0, nil, err
	}
	var wg sync.WaitGroup
	errs := make([]error, 64)
	for w := range errs {
		wg.Go(func() {
			for i := w; i < keys && errs[w] == nil; i += len(errs) {
				// As long as a real key: a prefix and 128 bits of a hash.
				key := fmt.Sprintf("aegis:{%016x%016x}", run, i)
				_, errs[w] = scripts.Decide(ctx, rdb, algorithm.Request{Counts: []algorithm.Count{{Key: key, Limit: limit}}, Cost: 1})
			}
		})
	}
	wg.Wait()
	after, err := usedMemory(ctx, rdb)
	if err := errors.Join(append(errs, err)...); err != nil {
		return 0, nil, err
	}
	if n, err := rdb.DBSize(ctx).Result(); err != nil || n != int64(keys) {
		return 0, nil, errors.Join(err, fmt.Errorf("%d keys instead of %d", n, keys))
	}
	return float64(after-before) / float64(keys), map[string]any{"keys": keys, "used_memory_before": before, "used_memory_after": after}, nil
}

func usedMemory(ctx context.Context, rdb *redis.Client) (int64, error) {
	info, err := rdb.Info(ctx, "memory").Result()
	if err != nil {
		return 0, err
	}
	for line := range strings.Lines(info) {
		if v, ok := strings.CutPrefix(line, "used_memory:"); ok {
			return strconv.ParseInt(strings.TrimSpace(v), 10, 64)
		}
	}
	return 0, errors.New("no used_memory in INFO")
}
