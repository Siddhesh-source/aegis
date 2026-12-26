package main

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"

	pb "github.com/Siddhesh-source/seki/sdk/go/sekiv1"
)

const policies = `{"namespace":"shop","policies":[
	{"id":"steady","match":{"user":"*"},"algorithm":{"type":"token_bucket","limit":%d,"window":"1s","burst":%[1]d},
	 "profile":"standard","accounting":"compensated","on_failure":{"mode":"closed"}},
	{"id":"hot","match":{"hot":"*"},"algorithm":{"type":"token_bucket","limit":1000,"window":"1s","burst":1000},
	 "profile":"leased","accounting":"compensated","on_failure":{"mode":"closed"}}]}`

// apply puts policies into force, as an operator does.
func apply(ctx context.Context, document, why string) error {
	const file = "deploy/compose/seki/trial.json" // the containers see this folder
	if err := os.WriteFile(file, []byte(document), 0o644); err != nil {
		return err
	}
	defer os.Remove(file)
	_, err := compose(ctx, "run", "--rm", "-T", "sekictl", "-reason", why, "apply", "/etc/seki/trial.json")
	return err
}

func sql(ctx context.Context, text string) error {
	_, err := compose(ctx, "exec", "-T", "postgres", "psql", "-U", "postgres", "-d", "seki", "-v", "ON_ERROR_STOP=1", "-qc", text)
	return err
}

func prepare(ctx context.Context) error {
	if _, err := compose(ctx, "up", "-d", "--wait", "redis", "postgres"); err != nil {
		return err
	}
	if _, err := compose(ctx, "run", "--rm", "-T", "install"); err != nil {
		return err
	}
	if err := sql(ctx, "CREATE ROLE second LOGIN PASSWORD 'everybody-knows-this' IN ROLE seki_follow"); err != nil {
		return err
	}
	if _, err := compose(ctx, "up", "-d"); err != nil {
		return err
	}
	time.Sleep(3 * time.Second)
	probe, err := os.ReadFile("deploy/compose/seki/probe.json")
	if err != nil {
		return err
	}
	if err := apply(ctx, string(probe), "for the probe"); err != nil {
		return err
	}
	return apply(ctx, fmt.Sprintf(policies, 1000), "for the load")
}

// load asks both nodes 100 times a second, half of it for a hot key. Whether
// they answer is what the alarms are about.
func load(ctx context.Context) {
	ctx = metadata.AppendToOutgoingContext(ctx, "authorization", "Bearer seki_example")
	var wg sync.WaitGroup
	for _, address := range []string{"127.0.0.1:8081", "127.0.0.1:8082"} {
		conn, err := grpc.NewClient(address, grpc.WithTransportCredentials(insecure.NewCredentials()))
		if err != nil {
			panic(err) // the address is a constant
		}
		defer conn.Close()
		node := pb.NewDecisionServiceClient(conn)
		for _, name := range []string{"user", "hot"} {
			wg.Go(func() {
				for ; ctx.Err() == nil; time.Sleep(40 * time.Millisecond) {
					limited, cancel := context.WithTimeout(ctx, time.Second)
					_, _ = node.Decide(limited, &pb.DecideRequest{Descriptors: map[string]string{name: "one"}})
					cancel()
				}
			})
		}
	}
	wg.Wait()
}

// tighten leaves Redis a little more memory than it uses now.
func tighten(ctx context.Context) error {
	text, err := compose(ctx, "exec", "-T", "redis", "redis-cli", "info", "memory")
	if err != nil {
		return err
	}
	_, rest, _ := strings.Cut(text, "used_memory:")
	used, err := strconv.Atoi(strings.TrimSpace(strings.SplitN(rest, "\n", 2)[0]))
	if err != nil {
		return err
	}
	_, err = compose(ctx, "exec", "-T", "redis", "redis-cli", "config", "set", "maxmemory", strconv.Itoa(used*100/85))
	return err
}

func nothing(context.Context) error { return nil }

// causes lists what goes wrong, and what of it at the same time.
func causes(start time.Time) [][]cause {
	do := func(args ...string) func(context.Context) error {
		return func(ctx context.Context) error { _, err := compose(ctx, args...); return err }
	}
	probe := func(limit string) func(context.Context) error {
		return func(ctx context.Context) error {
			text, err := os.ReadFile("deploy/compose/seki/probe.json")
			if err != nil {
				return err
			}
			return apply(ctx, strings.Replace(string(text), `"limit": 20`, `"limit": `+limit, 1), "a mistake")
		}
	}
	return [][]cause{{
		{"Redis has little memory", []string{"SekiRedisFull"},
			tighten,
			do("exec", "-T", "redis", "redis-cli", "config", "set", "maxmemory", "256mb"), 5 * time.Minute},
		{"a node cannot log in any more, and policies change to more than the probe expects", []string{"SekiTooManyAdmitted", "SekiPoliciesDiffer"},
			func(ctx context.Context) error {
				if err := sql(ctx, "ALTER ROLE second NOLOGIN; SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE usename = 'second'"); err != nil {
					return err
				}
				return probe("30")(ctx)
			},
			func(ctx context.Context) error {
				if err := sql(ctx, "ALTER ROLE second LOGIN"); err != nil {
					return err
				}
				return probe("20")(ctx)
			}, 5 * time.Minute},
	}, {
		{"Redis stops", []string{"SekiDegraded", "SekiErrorBudgetFast", "SekiErrorBudgetSlow"}, do("stop", "redis"), do("start", "redis"), 5 * time.Minute},
	}, {
		{"the probe stops", []string{"SekiProbeSilent"}, do("stop", "probe"), do("start", "probe"), 9 * time.Minute},
		{"a node freezes again and again while it holds budgets", []string{"SekiBudgetsLost"},
			func(ctx context.Context) error {
				for ctx.Err() == nil {
					if _, err := compose(ctx, "pause", "seki-2"); err != nil {
						return err
					}
					time.Sleep(1500 * time.Millisecond)
					if _, err := compose(context.WithoutCancel(ctx), "unpause", "seki-2"); err != nil {
						return err
					}
					select {
					case <-ctx.Done():
					case <-time.After(20 * time.Second):
					}
				}
				return nil
			}, nothing, 12 * time.Minute},
		{"new policies allow 5 a second instead of 1000", []string{"SekiRefusalsJumped"},
			func(ctx context.Context) error {
				select { // it compares with what was ten minutes ago
				case <-ctx.Done():
				case <-time.After(time.Until(start.Add(12 * time.Minute))):
				}
				return apply(ctx, fmt.Sprintf(policies, 5), "a mistake")
			}, nothing, 15 * time.Minute},
	}}
}
