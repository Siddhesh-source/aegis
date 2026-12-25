// Command load measures a server with the rig of package load.
//
//	load -url http://127.0.0.1:8080/healthz -rate 30000 -for 20s
//	load -url ... -rate 30000 -for 20s -target B01 -machine "..." -topology "..."
//
// With -target it runs three times and writes the result that repocheck reads.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"time"

	"github.com/Siddhesh-source/aegis/internal/evidence"
	"github.com/Siddhesh-source/aegis/internal/load"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := run(ctx); err != nil {
		fmt.Fprintln(os.Stderr, "load:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context) error {
	url := flag.String("url", "http://127.0.0.1:8080/healthz", "what to ask")
	rate := flag.Int("rate", 1000, "requests a second")
	length := flag.Duration("for", 10*time.Second, "how long")
	workers := flag.Int("workers", 256, "most requests under way at once")
	target := flag.String("target", "", "write an accepted result for this target of bench/targets.json")
	machine := flag.String("machine", "", "CPU, cores, memory, system")
	topology := flag.String("topology", "", "what runs where")
	flag.Parse()

	var commit string
	if *target != "" {
		if *machine == "" || *topology == "" {
			return errors.New("a result needs -machine and -topology")
		}
		var err error
		if commit, err = evidence.Commit(); err != nil {
			return err
		}
	}

	client := &http.Client{Transport: &http.Transport{
		MaxIdleConnsPerHost: *workers, MaxConnsPerHost: *workers,
		DialContext: (&net.Dialer{Timeout: time.Second}).DialContext,
	}}
	send := func(ctx context.Context, _ int) (load.Answer, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, *url, nil)
		if err != nil {
			return load.Answer{}, err
		}
		resp, err := client.Do(req)
		if err != nil {
			return load.Answer{}, err
		}
		defer resp.Body.Close()
		if _, err := io.Copy(io.Discard, resp.Body); err != nil {
			return load.Answer{}, err
		}
		if resp.StatusCode/100 != 2 {
			return load.Answer{}, errors.New(resp.Status)
		}
		return load.Answer{}, nil
	}
	plan := load.Plan{Rate: *rate, Duration: *length, Workers: *workers, Timeout: 5 * time.Second}

	runs := 1
	if *target != "" {
		runs = 3
		// Connections and caches are warm in every counted run.
		if _, err := load.Run(ctx, load.Plan{Rate: *rate, Duration: 2 * time.Second, Workers: *workers, Timeout: 5 * time.Second}, nil, send); err != nil {
			return err
		}
	}
	var reports []load.Report
	for range runs {
		r, err := load.Run(ctx, plan, nil, send)
		if err != nil {
			return err
		}
		if err := evidence.Write(os.Stdout, r); err != nil {
			return err
		}
		reports = append(reports, r)
	}
	if *target == "" {
		return nil
	}
	var achieved []float64
	for _, r := range reports {
		achieved = append(achieved, r.Achieved)
	}
	return evidence.Save(evidence.Result{Target: *target, Commit: commit, Machine: *machine, Topology: *topology,
		Command: "go run ./cmd/load " + strings.Join(os.Args[1:], " "), Offered: reports[0].Offered, Runs: achieved}, reports)
}
