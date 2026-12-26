// Command compete measures B21, how fairly tenants share one limit, and B22,
// what a limit that follows its service is worth.
//
//	compete -redis ADDRESS
//
// The service behind the limits of B22 is a queue in this program, so its
// capacity is known. Add -machine and -topology to write accepted results.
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

	"github.com/Siddhesh-source/seki/internal/evidence"
	"github.com/Siddhesh-source/seki/internal/rig"
)

const workers = 256

type options struct {
	step, follow time.Duration
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := run(ctx); err != nil {
		fmt.Fprintln(os.Stderr, "compete:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context) error {
	var o options
	redis := flag.String("redis", "127.0.0.1:6390", "address of Redis")
	flag.DurationVar(&o.step, "for", 20*time.Second, "length of each run of B21")
	flag.DurationVar(&o.follow, "follow", time.Minute, "length of each run of B22")
	runs := flag.Int("runs", 3, "runs of each")
	machine := flag.String("machine", "", "CPU, cores, memory, system")
	topology := flag.String("topology", "", "what runs where")
	flag.Parse()
	commit := ""
	if *machine != "" && *topology != "" {
		var err error
		if commit, err = evidence.Commit(); err != nil {
			return err
		}
	}
	r, err := rig.New(ctx, map[string]string{"bench": `{"namespace":"bench","policies":[` + strings.Join(append(tenantPolicies(), servicePolicies()...), ",") + `]}`})
	if err != nil {
		return err
	}
	defer r.Close()
	r.Redis = []string{*redis}
	var fairness, gains []float64
	var tenants []shared
	var services []followed
	err = r.With(ctx, 2, 2, func(n *rig.Nodes) error {
		for range *runs {
			s, err := share(ctx, o, n)
			if err != nil {
				return err
			}
			f, err := follow(ctx, o, n)
			if err != nil {
				return err
			}
			if err := errors.Join(evidence.Write(os.Stdout, s), evidence.Write(os.Stdout, f)); err != nil {
				return err
			}
			tenants, services = append(tenants, s), append(services, f)
			fairness, gains = append(fairness, s.With.Jain), append(gains, f.Gain)
		}
		return nil
	})
	if err != nil {
		return err
	}
	fmt.Printf("B21 %.4f\nB22 %.3f\n", fairness, gains)
	if commit == "" {
		return nil
	}
	save := func(target string, rate float64, runs []float64, raw any) error {
		return evidence.Save(evidence.Result{Target: target, Commit: commit, Machine: *machine, Topology: *topology,
			Command: "go run ./cmd/compete " + strings.Join(os.Args[1:], " "), Offered: rate, Runs: runs}, raw)
	}
	return errors.Join(save("B21", float64(len(schedule())), fairness, tenants), save("B22", float64(offered*(1+len(fixed))), gains, services))
}
