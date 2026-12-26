// Command overload measures what callers see while something is wrong: B10 and
// B12 while Redis hangs and returns, B11 at ten times the rated load, and what
// millions of new keys do.
//
//	overload -redis ADDRESS -container NAME
//
// It builds and starts the nodes itself. Add -machine and -topology to write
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
	"strings"
	"time"

	"github.com/Siddhesh-source/seki/internal/evidence"
)

const (
	timeout = time.Second
	workers = 1024
	keys    = 100_000
)

type options struct {
	redis, container string
	runs             int
	step             time.Duration
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := run(ctx); err != nil {
		fmt.Fprintln(os.Stderr, "overload:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context) error {
	var o options
	flag.StringVar(&o.redis, "redis", "127.0.0.1:6390", "the Redis to use; it is emptied")
	flag.StringVar(&o.container, "container", "seki-bench", "its Docker container, which is paused")
	flag.IntVar(&o.runs, "runs", 3, "runs of each benchmark")
	flag.DurationVar(&o.step, "step", 10*time.Second, "length of each part of a run")
	only := flag.String("only", "", "outages, floods or strangers; empty for all")
	many := flag.Int("strangers", 5_000_000, "new keys of one namespace")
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
	save := func(target string, offered float64, runs []float64, raw any) error {
		fmt.Printf("%s %.3f\n", target, runs)
		if err := evidence.Write(os.Stdout, raw); err != nil || commit == "" {
			return err
		}
		return evidence.Save(evidence.Result{Target: target, Commit: commit, Machine: *machine, Topology: *topology,
			Command: "go run ./cmd/overload " + strings.Join(os.Args[1:], " "), Offered: offered, Runs: runs}, raw)
	}
	for _, part := range []struct {
		name string
		run  func() error
	}{
		{"outages", func() error { return outages(ctx, o, save) }},
		{"floods", func() error { return floods(ctx, o, save) }},
		{"strangers", func() error { return meet(ctx, o, *many, commit) }},
	} {
		if *only != "" && *only != part.name {
			continue
		}
		if err := part.run(); err != nil {
			return fmt.Errorf("%s: %w", part.name, err)
		}
	}
	return nil
}

type saver func(target string, offered float64, runs []float64, raw any) error

var errNoDecision = errors.New("some requests got no decision")
