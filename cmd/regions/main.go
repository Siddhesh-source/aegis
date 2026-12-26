// Command regions measures limits that two simulated regions share: B19, how
// long a decision takes with regional budgets, and B20, whether a strict limit
// gives too much while regions are cut off. It also compares the profiles.
//
//	regions -redis ADDRESS,ADDRESS -postgres DSN
//
// Both regions are on this machine. Each has a node and a Redis of its own. The
// second one reaches PostgreSQL through a wire that is 100 ms long, there and
// back. Add -machine and -topology to write accepted results.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"time"

	"github.com/Siddhesh-source/seki/internal/evidence"
	"github.com/Siddhesh-source/seki/internal/rig"
	"github.com/Siddhesh-source/seki/internal/storage"
)

const simulated = "simulated: two nodes on one machine, each with a Redis of its own; the second one reaches the coordinator with a delay"

type options struct {
	redis, postgres  string
	delay, step, cut time.Duration
	runs             int
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := run(ctx); err != nil {
		fmt.Fprintln(os.Stderr, "regions:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context) error {
	var o options
	flag.StringVar(&o.redis, "redis", "127.0.0.1:6390,127.0.0.1:6394", "a Redis for each region")
	flag.StringVar(&o.postgres, "postgres", "", "DSN of the coordinator, as a URL")
	flag.DurationVar(&o.delay, "delay", 100*time.Millisecond, "between the regions, there and back")
	flag.DurationVar(&o.step, "for", 10*time.Second, "length of each run of B19 and the comparison")
	flag.DurationVar(&o.cut, "cut", 40*time.Second, "length of each run of B20")
	flag.IntVar(&o.runs, "runs", 3, "runs of each")
	machine := flag.String("machine", "", "CPU, cores, memory, system")
	topology := flag.String("topology", "", "what runs where")
	flag.Parse()
	commit := ""
	if *machine != "" && *topology != "" {
		if !strings.Contains(*topology, "simulated") {
			return errors.New("the topology has to say that the regions are simulated")
		}
		var err error
		if commit, err = evidence.Commit(); err != nil {
			return err
		}
	}
	if err := storage.InstallPostgres(ctx, o.postgres); err != nil {
		return err
	}
	quick, err := compare(ctx, o)
	if err != nil {
		return err
	}
	if err := evidence.Write(os.Stdout, quick); err != nil {
		return err
	}
	var all []apart
	var violations []float64
	for i := range o.runs {
		a, err := separate(ctx, o, i)
		if err != nil {
			return err
		}
		if err := evidence.Write(os.Stdout, a); err != nil {
			return err
		}
		all, violations = append(all, a), append(violations, float64(len(a.Violations)))
	}
	fmt.Printf("B19 %.2f\nB20 %.0f\n", quick.P99, violations)
	for _, p := range quick.Profiles {
		fmt.Printf("%-9s", p.Name)
		for _, r := range p.Regions {
			fmt.Printf(" p50 %6.2f ms  p99 %6.2f ms ", ms(r.P50), ms(r.P99))
		}
		fmt.Printf(" given %.1f%%\n", 100*p.Given)
	}
	if commit == "" {
		return nil
	}
	save := func(target string, rate float64, runs []float64, raw any) error {
		return evidence.Save(evidence.Result{Target: target, Commit: commit, Machine: *machine, Topology: *topology,
			Command: "go run ./cmd/regions " + strings.Join(os.Args[1:], " "), Offered: rate, Runs: runs}, raw)
	}
	return errors.Join(save("B19", 2*quickRate, quick.P99, quick), save("B20", 2*cutRate, violations, all))
}

func ms(d time.Duration) float64 { return d.Seconds() * 1000 }

// regions prepares two of them. The wires lead to the coordinator.
func regions(ctx context.Context, o options, policies string) (*rig.Rig, [2]*rig.Wire, error) {
	var wires [2]*rig.Wire
	at := strings.Split(o.redis, ",")
	if len(at) != len(wires) {
		return nil, wires, errors.New("each of the two regions needs a Redis")
	}
	u, err := url.Parse(o.postgres)
	if err != nil {
		return nil, wires, err
	}
	for i := range wires {
		if wires[i], err = rig.NewWire(ctx, u.Host, time.Duration(i)*o.delay); err != nil {
			return nil, wires, err
		}
	}
	r, err := rig.New(ctx, map[string]string{"bench": policies})
	if err != nil {
		return nil, wires, err
	}
	r.Through = func(node int) string { return at[node] }
	r.Postgres = func(node int) string {
		through := *u
		through.Host = wires[node].Addr
		return through.String()
	}
	return r, wires, nil
}
