// Command leases measures B18: what budgets promise while nodes break.
//
//	leases -redis ADDRESS
//
// Add -machine and -topology to write accepted results.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"time"

	"github.com/Siddhesh-source/seki/internal/evidence"
)

const workers = 256

type options struct {
	redis string
	chaos time.Duration
	runs  int
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := run(ctx); err != nil {
		fmt.Fprintln(os.Stderr, "leases:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context) error {
	var o options
	flag.StringVar(&o.redis, "redis", "127.0.0.1:6390", "where Redis is")
	flag.DurationVar(&o.chaos, "chaos", time.Minute, "length of each run")
	flag.IntVar(&o.runs, "runs", 3, "runs of each")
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
	var broken []chaos
	var violations []float64
	for i := range o.runs {
		c, err := survive(ctx, o, i)
		if err != nil {
			return err
		}
		if err := evidence.Write(os.Stdout, c); err != nil {
			return err
		}
		broken, violations = append(broken, c), append(violations, float64(len(c.Violations)))
	}
	fmt.Printf("B18 %.0f\n", violations)
	if commit == "" {
		return nil
	}
	return evidence.Save(evidence.Result{Target: "B18", Commit: commit, Machine: *machine, Topology: *topology,
		Command: "go run ./cmd/leases " + strings.Join(os.Args[1:], " "), Offered: 2 * hotKeys * each, Runs: violations}, broken)
}
