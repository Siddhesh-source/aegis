// Command seki-probe checks from outside that a limit holds. It uses a limit up
// again and again, through all nodes, and counts what they let through. Nothing
// in a node takes part in the verdict.
//
//	SEKI_TOKEN=... seki-probe -address seki-nodes:8081 -limit 20
//
// It needs a policy with a sliding_window_log for the descriptor probe, with
// this limit and a window of an hour. That is exact, and has no edge at which
// the count starts afresh.
package main

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"

	pb "github.com/Siddhesh-source/seki/sdk/go/sekiv1"
)

func main() {
	log := slog.New(slog.NewJSONHandler(os.Stderr, nil))
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, log); err != nil {
		log.Error("stopped", "error", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, log *slog.Logger) error {
	address := flag.String("address", "", "NAME:PORT for gRPC; all addresses of the name are asked")
	plaintext := flag.Bool("plaintext", false, "no TLS")
	ca := flag.String("ca", "", "file with the certificate authority of the nodes, if not one of the system")
	limit := flag.Int("limit", 20, "what the policy allows")
	every := flag.Duration("every", 30*time.Second, "time between two rounds")
	listen := flag.String("listen", ":9091", "where Prometheus finds the metrics")
	flag.Parse()
	if *address == "" || *limit < 1 || *every < time.Second {
		return errors.New("needs an -address, a -limit above 0 and at least a second between rounds")
	}
	secure := insecure.NewCredentials()
	if !*plaintext {
		config := &tls.Config{MinVersion: tls.VersionTLS12}
		if *ca != "" {
			text, err := os.ReadFile(*ca)
			if err != nil {
				return err
			}
			config.RootCAs = x509.NewCertPool()
			if !config.RootCAs.AppendCertsFromPEM(text) {
				return fmt.Errorf("%s holds no certificate", *ca)
			}
		}
		secure = credentials.NewTLS(config)
	}
	name, port, err := net.SplitHostPort(*address)
	if err != nil {
		return err
	}
	n := nodes{name, port, os.Getenv("SEKI_TOKEN"), secure, net.DefaultResolver.LookupHost}

	registry := prometheus.NewRegistry()
	number := func(name, help string) prometheus.Counter {
		c := prometheus.NewCounter(prometheus.CounterOpts{Name: name, Help: help})
		registry.MustRegister(c)
		return c
	}
	excess := number("seki_probe_excess_total", "Requests that were let through beyond the limit.")
	missing := number("seki_probe_missing_total", "Requests that were refused although the limit had room.")
	unsure := number("seki_probe_unsure_total", "Rounds in which not every request got an answer.")
	last := prometheus.NewGauge(prometheus.GaugeOpts{Name: "seki_probe_last_round_timestamp_seconds", Help: "When a round was complete."})
	registry.MustRegister(last)
	last.SetToCurrentTime() // or the alarm for a silent probe rings at the start
	server := &http.Server{Addr: *listen, Handler: promhttp.HandlerFor(registry, promhttp.HandlerOpts{}), ReadHeaderTimeout: 5 * time.Second}
	failed := make(chan error, 1)
	go func() { failed <- server.ListenAndServe() }()
	defer server.Close()

	for {
		r := n.check(ctx, *limit)
		excess.Add(float64(r.excess))
		missing.Add(float64(r.missing))
		switch {
		case ctx.Err() != nil:
			return nil
		case r.excess > 0:
			log.Error("a limit let through too many", "limit", *limit, "excess", r.excess)
		case r.err != nil:
			log.Warn("a round says nothing", "error", r.err)
		}
		if r.err == nil {
			last.SetToCurrentTime()
		} else {
			unsure.Inc()
		}
		select {
		case <-ctx.Done():
			return nil
		case err := <-failed:
			return err
		case <-time.After(*every):
		}
	}
}

// nodes are all that answer to one name.
type nodes struct {
	name, port, token string
	secure            credentials.TransportCredentials
	lookup            func(ctx context.Context, name string) ([]string, error)
}

// check does one round, in which each node gets its turns. It looks them up
// each time: gRPC itself would stay with those that it found first, and nobody
// would check a node that started later.
func (n nodes) check(ctx context.Context, limit int) round {
	found, err := n.lookup(ctx, n.name)
	if err != nil {
		return round{err: err}
	}
	var clients []pb.DecisionServiceClient
	for _, ip := range found {
		conn, err := grpc.NewClient("passthrough:///"+net.JoinHostPort(ip, n.port), grpc.WithTransportCredentials(n.secure),
			grpc.WithAuthority(net.JoinHostPort(n.name, n.port))) // the name in its certificate
		if err != nil {
			return round{err: err}
		}
		defer conn.Close()
		clients = append(clients, pb.NewDecisionServiceClient(conn))
	}
	var turn atomic.Int64
	return check(ctx, limit, func(ctx context.Context, key string) (allowed bool, err error) {
		ctx = metadata.AppendToOutgoingContext(ctx, "authorization", "Bearer "+n.token)
		client := clients[int(turn.Add(1))%len(clients)]
		d, err := client.Decide(ctx, &pb.DecideRequest{Descriptors: map[string]string{"probe": key}})
		if err == nil && d.Degraded {
			err = errors.New("a failure mode decided")
		}
		return d.GetAllowed(), err
	})
}

type round struct {
	excess, missing int
	err             error // not every request got an answer
}

// check uses up a new limit, by twice as many requests as it allows, eight at
// a time. Too many are too many, even if some answers are lost. Too few say
// something only if none is.
func check(ctx context.Context, limit int, ask func(context.Context, string) (bool, error)) (r round) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	key := rand.Text()
	places := make(chan struct{}, 8)
	var mu sync.Mutex
	var wg sync.WaitGroup
	admitted := 0
	for range 2 * limit {
		places <- struct{}{}
		wg.Go(func() {
			defer func() { <-places }()
			allowed, err := ask(ctx, key)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				r.err = err
			} else if allowed {
				admitted++
			}
		})
	}
	wg.Wait()
	r.excess = max(0, admitted-limit)
	if r.err == nil {
		r.missing = max(0, limit-admitted)
	}
	return r
}
