// Command clients measures what a client library costs: B14, the Go SDK
// against plain gRPC, and B15, a batch against as many calls in a row.
//
//	clients -redis ADDRESS
//
// It builds and starts a node itself. Add -machine and -topology to write
// accepted results.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/Siddhesh-source/seki/internal/evidence"
	"github.com/Siddhesh-source/seki/internal/load"
	"github.com/Siddhesh-source/seki/internal/rig"
	seki "github.com/Siddhesh-source/seki/sdk/go"
	pb "github.com/Siddhesh-source/seki/sdk/go/sekiv1"
)

const (
	rate   = 2000 // requests a second, half of them through the SDK
	size   = 100  // of a batch
	rounds = 100  // of B15
	users  = 100_000
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := run(ctx); err != nil {
		fmt.Fprintln(os.Stderr, "clients:", err)
		os.Exit(1)
	}
}

// result is one run. Times are in milliseconds.
type result struct {
	Load     load.Report `json:"load"`
	SDK      [2]float64  `json:"sdk_p50_p99_ms"`
	Plain    [2]float64  `json:"plain_p50_p99_ms"`
	Batches  float64     `json:"batches_ms"`
	InARow   float64     `json:"calls_in_a_row_ms"`
	Overhead float64     `json:"overhead_p99_ms"`
	Speedup  float64     `json:"speedup"`
}

func run(ctx context.Context) error {
	redis := flag.String("redis", "127.0.0.1:6390", "the Redis to use")
	runs := flag.Int("runs", 3, "runs of the benchmark")
	step := flag.Duration("step", 15*time.Second, "time of the load for B14")
	machine := flag.String("machine", "", "CPU, cores, memory, system")
	topology := flag.String("topology", "", "what runs where")
	flag.Parse()
	runtime.GOMAXPROCS(4) // see D-033

	var commit string
	if *machine != "" && *topology != "" {
		var err error
		if commit, err = evidence.Commit(); err != nil {
			return err
		}
	}
	r, err := rig.New(ctx, map[string]string{"bench": rig.Policy("bench", 1_000_000)})
	if err != nil {
		return err
	}
	defer r.Close()
	r.Redis = []string{*redis}
	var all []result
	var overhead, speedup []float64
	for range *runs {
		var one result
		if err := r.With(ctx, 1, 4, func(n *rig.Nodes) (err error) { one, err = measure(ctx, n, *step); return err }); err != nil {
			return err
		}
		all, overhead, speedup = append(all, one), append(overhead, one.Overhead), append(speedup, one.Speedup)
		fmt.Printf("B14 %.3f ms (SDK %.3f, plain %.3f), B15 %.1f times\n", one.Overhead, one.SDK[1], one.Plain[1], one.Speedup)
	}
	if commit == "" {
		return nil
	}
	command := "go run ./cmd/clients " + strings.Join(os.Args[1:], " ")
	return errors.Join(
		evidence.Save(evidence.Result{Target: "B14", Commit: commit, Machine: *machine, Topology: *topology, Command: command, Offered: rate, Runs: overhead}, all),
		evidence.Save(evidence.Result{Target: "B15", Commit: commit, Machine: *machine, Topology: *topology, Command: command, Runs: speedup}, all))
}

func measure(ctx context.Context, n *rig.Nodes, step time.Duration) (out result, err error) {
	c, err := n.SDK()
	if err != nil {
		return out, err
	}
	defer c.Close()
	user := func(i int) map[string]string { return map[string]string{"user": fmt.Sprint(i % users)} }

	// The two take turns, so that whatever disturbs one disturbs the other.
	took := make([]time.Duration, int(rate*step.Seconds()))
	out.Load, err = load.Run(ctx, load.Plan{Rate: rate, Duration: step, Workers: 64, Timeout: time.Second}, nil, func(ctx context.Context, i int) (load.Answer, error) {
		var a load.Answer
		start := time.Now()
		if i%2 == 0 {
			d, err := c.Decide(ctx, seki.Request{Descriptors: user(i)})
			if err == nil && d.Reason == seki.NoNode {
				err = errors.New("no node")
			}
			if err != nil {
				return a, err
			}
			a.Admitted, a.Degraded = d.Allowed, d.Degraded
		} else {
			d, err := n.Clients[0].Decide(n.Sign(ctx), &pb.DecideRequest{Descriptors: user(i)})
			if err != nil {
				return a, err
			}
			a.Admitted, a.Degraded = d.Allowed, d.Degraded
		}
		took[i] = time.Since(start)
		return a, nil
	})
	if err != nil {
		return out, err
	}
	if out.Load.Failed > 0 {
		return out, fmt.Errorf("%d requests got no decision: %v", out.Load.Failed, out.Load.Failures)
	}
	var sdk, plain []time.Duration
	for i, t := range took {
		if i%2 == 0 {
			sdk = append(sdk, t)
		} else {
			plain = append(plain, t)
		}
	}
	out.SDK, out.Plain = percentiles(sdk), percentiles(plain)
	out.Overhead = out.SDK[1] - out.Plain[1]

	var batches, row time.Duration
	for round := range rounds {
		items := make([]seki.Request, size)
		for i := range items {
			items[i].Descriptors = user(round*size + i)
		}
		start := time.Now()
		all, err := c.DecideBatch(ctx, items)
		batches += time.Since(start)
		if err != nil {
			return out, err
		}
		for _, r := range all {
			if r.Err != nil || r.Decision.Degraded {
				return out, fmt.Errorf("an item of a batch got no decision: %+v", r)
			}
		}
		start = time.Now()
		for _, r := range items {
			if d, err := c.Decide(ctx, r); err != nil || d.Degraded {
				return out, fmt.Errorf("a call got no decision: %+v %w", d, err)
			}
		}
		row += time.Since(start)
	}
	out.Batches, out.InARow = ms(batches), ms(row)
	out.Speedup = out.InARow / out.Batches
	return out, nil
}

func ms(d time.Duration) float64 { return float64(d) / float64(time.Millisecond) }

func percentiles(all []time.Duration) [2]float64 {
	slices.Sort(all)
	return [2]float64{ms(all[len(all)/2]), ms(all[(99*len(all)+99)/100-1])}
}
