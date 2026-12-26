package main

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Siddhesh-source/seki/internal/load"
	"github.com/Siddhesh-source/seki/internal/rig"
	pb "github.com/Siddhesh-source/seki/sdk/go/sekiv1"
)

// The tenants of B21. The first asks for 10 times its share, the others for a
// fifth more than theirs, so everybody could use more.
var weights = []int{1, 1, 1, 1, 1, 2, 2, 2, 3, 3}

const unit = 100 // requests a second for a weight of 1

// shared is one run of B21.
type shared struct {
	With    division `json:"with_shares"`
	Without division `json:"without_shares"`
}

type division struct {
	Jain     float64     `json:"fairness_index"`
	Given    float64     `json:"admitted_of_what_the_limit_allows"`
	Admitted []int       `json:"admitted_for_each_tenant"`
	Report   load.Report `json:"report"`
}

func capacity() (all int) {
	for _, w := range weights {
		all += w * unit
	}
	return all
}

func tenantPolicies() []string {
	var members []string
	for i, w := range weights {
		members = append(members, fmt.Sprintf(`"t%d":{"weight":%d}`, i, w))
	}
	const text = `{"id":%q,"match":{%s},"algorithm":{"type":"token_bucket","limit":%d,"window":"1s","burst":%d},"profile":"standard","accounting":"compensated","on_failure":{"mode":"closed"}%s}`
	return []string{
		fmt.Sprintf(text, "with", `"round":"*","tenant":"*"`, capacity(), capacity(), `,"shares":{"by":"tenant","members":{`+strings.Join(members, ",")+`}}`),
		fmt.Sprintf(text, "without", `"first":"*"`, capacity(), capacity(), "")}
}

// schedule says whose turn it is within one second. Everybody asks evenly.
func schedule() []int {
	type turn struct {
		at  float64
		who int
	}
	var turns []turn
	for who, w := range weights {
		n := w * unit * 6 / 5
		if who == 0 {
			n = w * unit * 10
		}
		for i := range n {
			turns = append(turns, turn{(float64(i) + .5) / float64(n), who})
		}
	}
	slices.SortStableFunc(turns, func(a, b turn) int { return cmp.Compare(a.at, b.at) })
	order := make([]int, len(turns))
	for i, t := range turns {
		order[i] = t.who
	}
	return order
}

func share(ctx context.Context, o options, n *rig.Nodes) (s shared, err error) {
	order, round := schedule(), fmt.Sprint(time.Now().UnixNano())
	divide := func(names func(tenant string) map[string]string) (d division, err error) {
		d.Admitted = make([]int, len(weights))
		var mu sync.Mutex
		d.Report, err = load.Run(ctx, load.Plan{Rate: len(order), Duration: o.step, Workers: workers, Timeout: time.Second}, nil,
			func(ctx context.Context, i int) (load.Answer, error) {
				who := order[i%len(order)]
				got, err := n.Client(i).Decide(n.Sign(ctx), &pb.DecideRequest{Descriptors: names(fmt.Sprint("t", who))})
				if err != nil {
					return load.Answer{}, err
				}
				if got.Allowed {
					mu.Lock()
					d.Admitted[who]++
					mu.Unlock()
				}
				return load.Answer{Admitted: got.Allowed}, nil
			})
		if err == nil && d.Report.Failed > 0 {
			err = fmt.Errorf("%d requests failed: %v", d.Report.Failed, d.Report.Failures)
		}
		d.Jain = jain(d.Admitted)
		d.Given = float64(d.Report.Admitted) / (float64(capacity()) * (1 + d.Report.Seconds))
		return d, err
	}
	if s.With, err = divide(func(t string) map[string]string { return map[string]string{"round": round, "tenant": t} }); err != nil {
		return s, err
	}
	s.Without, err = divide(func(string) map[string]string { return map[string]string{"first": round} })
	return s, err
}

// jain is 1 if everybody got the same for their weight, and 1/n if one got all.
func jain(admitted []int) float64 {
	var sum, squares float64
	for i, n := range admitted {
		x := float64(n) / float64(weights[i])
		sum, squares = sum+x, squares+x*x
	}
	return sum * sum / (float64(len(admitted)) * squares)
}
