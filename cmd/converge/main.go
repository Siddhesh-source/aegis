// Command converge measures B13: how long after a change of the policies the
// last of five nodes decides by it, while requests come in.
//
//	converge -redis ADDRESS -postgres DSN
//
// It builds and starts the nodes itself. Add -machine and -topology to write
// an accepted result.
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
	"sync/atomic"
	"time"

	"golang.org/x/sync/errgroup"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/Siddhesh-source/seki/internal/control"
	"github.com/Siddhesh-source/seki/internal/evidence"
	"github.com/Siddhesh-source/seki/internal/load"
	"github.com/Siddhesh-source/seki/internal/rig"
	pb "github.com/Siddhesh-source/seki/sdk/go/sekiv1"
)

const (
	nodes   = 5
	changes = 100
	rate    = 5000 // requests a second, over all nodes
	base    = 1000 // version n has a limit of base+n
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := run(ctx); err != nil {
		fmt.Fprintln(os.Stderr, "converge:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context) error {
	redis := flag.String("redis", "127.0.0.1:6390", "the Redis to use")
	dsn := flag.String("postgres", "", "the PostgreSQL to use, as its owner")
	runs := flag.Int("runs", 3, "runs of the benchmark")
	step := flag.Duration("step", 300*time.Millisecond, "time from one change to the next")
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
	if err := control.Install(ctx, *dsn); err != nil {
		return err
	}
	store, err := control.Open(ctx, *dsn)
	if err != nil {
		return err
	}
	defer store.Close()
	var all []result
	var worst []float64
	for i := range *runs {
		// A namespace of its own: history cannot be removed.
		one, err := measure(ctx, store, fmt.Sprintf("bench%d-%d", time.Now().Unix(), i), *redis, *dsn, *step)
		if err != nil {
			return err
		}
		all, worst = append(all, one), append(worst, one.P99)
		fmt.Printf("B13 p99 %.3f s, slowest %.3f s, load %.0f/s, %d without a decision, %d asked again\n",
			one.P99, slices.Max(one.Seconds), one.Load.Achieved, one.Load.Failed, one.Again)
	}
	if commit == "" {
		return nil
	}
	return evidence.Save(evidence.Result{Target: "B13", Commit: commit, Machine: *machine, Topology: *topology,
		Command: "go run ./cmd/converge " + strings.Join(os.Args[1:], " "), Offered: rate, Runs: worst}, all)
}

type result struct {
	Load    load.Report `json:"load"`
	Seconds []float64   `json:"seconds"` // from each change to the last node
	P99     float64     `json:"p99_seconds"`
	Again   int64       `json:"asked_again"` // a node gave no decision, so it was asked again
}

func measure(ctx context.Context, store *control.Store, namespace, redis, dsn string, step time.Duration) (out result, err error) {
	r, err := rig.New(ctx, map[string]string{namespace: ""})
	if err != nil {
		return out, err
	}
	defer r.Close()
	r.Redis, r.Control = []string{redis}, dsn

	started := make([]time.Time, changes+2) // by version
	change := func(version int64) error {
		c := control.Change{Action: control.Save, Actor: "converge", Reason: "benchmark", State: control.State{Namespace: namespace}, Document: rig.Policy(namespace, base+int(version))}
		now, err := store.Apply(ctx, 2*version-2, c)
		if err != nil {
			return err
		}
		c.Action, c.Version = control.Activate, version
		started[version] = time.Now()
		_, err = store.Apply(ctx, now.Revision, c)
		return err
	}
	if err := change(1); err != nil {
		return out, err
	}
	ctx, cancel := context.WithTimeout(ctx, 2*changes*step+time.Minute) // a node may never get there
	defer cancel()
	seen := make([][]time.Time, nodes) // when each node first had a version
	var again atomic.Int64
	err = r.With(ctx, nodes, 1, func(n *rig.Nodes) error {
		g, ctx := errgroup.WithContext(ctx)
		for i := range nodes {
			g.Go(func() (err error) { seen[i], err = watch(ctx, n, i, namespace, &again); return err })
		}
		g.Go(func() (err error) {
			out.Load, err = load.Run(ctx, load.Plan{Rate: rate, Duration: time.Duration(changes+4) * step, Workers: 256, Timeout: time.Second}, nil, n.Ask(namespace, 100_000))
			if err == nil && out.Load.Failed*100 > out.Load.Sent { // then it was not under load
				err = fmt.Errorf("%d of %d requests got no decision: %v", out.Load.Failed, out.Load.Sent, out.Load.Failures)
			}
			return err
		})
		g.Go(func() error {
			tick := time.NewTicker(step)
			defer tick.Stop()
			for version := int64(2); version <= changes+1; version++ {
				select {
				case <-ctx.Done():
					return ctx.Err()
				case <-tick.C:
				}
				if err := change(version); err != nil {
					return err
				}
			}
			return nil
		})
		return g.Wait()
	})
	if err != nil {
		return out, err
	}
	out.Again = again.Load()
	for version := 2; version <= changes+1; version++ {
		var last time.Time
		for _, at := range seen {
			if at[version].After(last) {
				last = at[version]
			}
		}
		out.Seconds = append(out.Seconds, last.Sub(started[version]).Seconds())
	}
	sorted := slices.Sorted(slices.Values(out.Seconds))
	out.P99 = sorted[(99*len(sorted)+99)/100-1]
	return out, nil
}

// watch asks one node again and again until it has all versions, and notes
// when it had each. A node that goes back, or mixes versions, is an error. One
// that is too busy to decide is asked again while the time runs on.
func watch(ctx context.Context, n *rig.Nodes, node int, namespace string, again *atomic.Int64) ([]time.Time, error) {
	seen := make([]time.Time, changes+2)
	last := int64(0)
	for last <= changes {
		d, err := n.Client(node).Decide(n.Sign(ctx), &pb.DecideRequest{Namespace: namespace, Descriptors: map[string]string{"user": "watch"}})
		if c := status.Code(err); ctx.Err() == nil && (c == codes.ResourceExhausted || c == codes.Unavailable || c == codes.DeadlineExceeded) {
			again.Add(1)
			time.Sleep(2 * time.Millisecond)
			continue
		}
		if err != nil {
			return nil, err
		}
		if d.PolicyVersion < last || d.Limit != base+d.PolicyVersion {
			return nil, errors.New("a node went back or mixed versions: " + d.String())
		}
		for now := time.Now(); last < d.PolicyVersion; {
			last++
			seen[last] = now
		}
		time.Sleep(2 * time.Millisecond)
	}
	return seen, nil
}
