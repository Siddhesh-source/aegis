package main

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/Siddhesh-source/seki/internal/load"
	"github.com/Siddhesh-source/seki/internal/rig"
	pb "github.com/Siddhesh-source/seki/sdk/go/sekiv1"
)

const (
	workers   = 256
	quickRate = 1000 // requests a second in each region, for B19
	quickKeys = 20

	sharedRate = 200 // in each region, for the comparison
	sharedKeys = 10
	refill     = 20 // for each key, in a second: half of what both regions ask for
)

// compared is the raw output of B19 and the comparison.
type compared struct {
	Regions  string           `json:"regions"`
	P99      []float64        `json:"p99_ms_of_the_slower_region"`
	First    [2]load.Report   `json:"first_seconds"` // when no region has a budget yet
	Runs     [][2]load.Report `json:"runs"`
	Profiles []profile        `json:"profiles"`
}

type profile struct {
	Name    string         `json:"name"`
	Given   float64        `json:"admitted_of_what_the_limit_allows"`
	Regions [2]load.Report `json:"regions"`
}

func policy(name, profile, algorithm string) string {
	return fmt.Sprintf(`{"id":%q,"match":{%q:"*"},"algorithm":%s,"profile":%q,"accounting":"compensated","on_failure":{"mode":"closed"}}`,
		name, name, algorithm, profile)
}

func bucket(rate int) string {
	return fmt.Sprintf(`{"type":"token_bucket","limit":%d,"window":"1s","burst":%d}`, rate, rate)
}

func document(policies ...string) string {
	return `{"namespace":"bench","policies":[` + strings.Join(policies, ",") + `]}`
}

// both sends load to both regions at once. name says which limit a request uses.
func both(ctx context.Context, n *rig.Nodes, p load.Plan, name func(i int) (kind, key string)) (reports [2]load.Report, err error) {
	var failed [2]error
	var wg sync.WaitGroup
	start := time.Now()
	for region := range reports {
		wg.Go(func() {
			reports[region], failed[region] = load.Run(ctx, p, nil, func(ctx context.Context, i int) (load.Answer, error) {
				sent := time.Since(start).Microseconds()
				kind, key := name(i)
				d, err := n.Client(2*i+region).Decide(n.Sign(ctx), &pb.DecideRequest{Descriptors: map[string]string{kind: key}})
				if err != nil {
					return load.Answer{}, err
				}
				return load.Answer{Key: key, Admitted: d.Allowed, Degraded: d.Degraded, At: sent, Cost: 1}, nil
			})
		})
	}
	wg.Wait()
	return reports, errors.Join(failed[:]...)
}

func compare(ctx context.Context, o options) (c compared, err error) {
	c.Regions = simulated
	r, _, err := regions(ctx, o, document(policy("quick", "regional", bucket(quickRate)),
		policy("regional", "regional", bucket(refill)), policy("strict", "strict", bucket(refill)), policy("apart", "standard", bucket(refill))))
	if err != nil {
		return c, err
	}
	defer r.Close()
	round := fmt.Sprint(time.Now().UnixNano())
	return c, r.With(ctx, 2, 2, func(n *rig.Nodes) error {
		measure := func(rate, keys int, last time.Duration, kind string) ([2]load.Report, error) {
			got, err := both(ctx, n, load.Plan{Rate: rate, Duration: last, Workers: workers, Timeout: 2 * time.Second},
				func(i int) (string, string) { return kind, fmt.Sprint(round, "-", i%keys) })
			for _, l := range got {
				if err == nil && l.Failed > 0 {
					err = fmt.Errorf("%s: %d of %d requests failed: %v", kind, l.Failed, l.Sent, l.Failures)
				}
			}
			return got, err
		}
		time.Sleep(time.Second) // the nodes connect
		if c.First, err = measure(quickRate/5, quickKeys, 3*time.Second, "quick"); err != nil {
			return err
		}
		for range o.runs {
			got, err := measure(quickRate, quickKeys, o.step, "quick")
			if err != nil {
				return err
			}
			if got[0].Admitted+got[1].Admitted != got[0].Sent+got[1].Sent {
				return errors.New("some were refused, although the limit is far away")
			}
			c.Runs, c.P99 = append(c.Runs, got), append(c.P99, ms(max(got[0].P99, got[1].P99)))
		}
		for _, name := range []string{"strict", "regional", "apart"} {
			got, err := measure(sharedRate, sharedKeys, o.step, name)
			if err != nil {
				return err
			}
			may := sharedKeys * refill * (1 + max(got[0].Seconds, got[1].Seconds))
			c.Profiles = append(c.Profiles, profile{name, float64(got[0].Admitted+got[1].Admitted) / may, got})
		}
		return nil
	})
}
