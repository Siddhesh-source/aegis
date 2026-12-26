package main

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/Siddhesh-source/seki/internal/bound"
	"github.com/Siddhesh-source/seki/internal/load"
	"github.com/Siddhesh-source/seki/internal/rig"
)

const (
	cutRate  = 200                     // requests a second in each region
	cutKeys  = 4                       // of each limit
	patience = 2500 * time.Millisecond // longer than a node waits
)

// apart is one run of B20.
type apart struct {
	Regions    string         `json:"regions"`
	Reports    [2]load.Report `json:"reports"`
	Unanswered int            `json:"refused_without_the_coordinator"`
	Events     []string       `json:"events"`
	Windows    []int64        `json:"admitted_in_each_window"`
	WindowSize int64          `json:"window_limit"`
	Violations []string       `json:"violations"`
}

// separate cuts regions off and joins them again, while both use strict limits
// up. A window that lasts the whole run needs no clock: its admissions are only
// added up. A limit that refills is checked over time.
func separate(ctx context.Context, o options, run int) (a apart, err error) {
	a.Regions, a.Violations = simulated, []string{}
	// A third of what is asked for, so it is used up long before the end.
	a.WindowSize = int64(o.cut.Seconds() * cutRate / cutKeys / 3)
	window := fmt.Sprintf(`{"type":"fixed_window","limit":%d,"calendar":"month","zone":"UTC"}`, a.WindowSize)
	r, wires, err := regions(ctx, o, document(policy("window", "strict", window), policy("refill", "strict", bucket(refill))))
	if err != nil {
		return a, err
	}
	defer r.Close()
	round := fmt.Sprint(time.Now().UnixNano(), run)
	return a, r.With(ctx, 2, 2, func(n *rig.Nodes) error {
		ctx, stop := context.WithCancel(ctx)
		defer stop()
		over := make(chan struct{})
		go func() { defer close(over); a.Events = cuts(ctx, wires) }()
		var mu sync.Mutex
		admitted := map[string][]bound.Admission{}
		var err error
		// The kind of limit is in front of the key, so one run uses both.
		a.Reports, err = both(ctx, n, load.Plan{Rate: cutRate, Duration: o.cut, Workers: workers, Timeout: patience,
			Each: func(_, _ time.Time, got load.Answer, err error) {
				mu.Lock()
				defer mu.Unlock()
				switch {
				case err != nil:
				case got.Admitted:
					admitted[got.Key] = append(admitted[got.Key], bound.Admission{At: got.At, Cost: 1})
				case got.Degraded:
					a.Unanswered++
				}
			}}, func(i int) (kind, key string) {
			return []string{"window", "refill"}[i%2], fmt.Sprint(round, "-", i%2, "-", i/2%cutKeys)
		})
		stop()
		<-over
		if err != nil {
			return err
		}
		for key, all := range admitted {
			if strings.HasPrefix(key, round+"-0-") {
				a.Windows = append(a.Windows, int64(len(all)))
				if int64(len(all)) > a.WindowSize {
					a.Violations = append(a.Violations, fmt.Sprintf("%s: %d", key, len(all)))
				}
				continue
			}
			v, found, err := bound.Check(all, bound.Rate{Burst: refill, Interval: 1e6 / refill, Slack: patience.Microseconds()})
			if err != nil {
				return err
			}
			if found {
				a.Violations = append(a.Violations, key+": "+v.String())
			}
		}
		for _, used := range a.Windows {
			if used < a.WindowSize*9/10 {
				return fmt.Errorf("only %d of %d were used, so this proves nothing", used, a.WindowSize)
			}
		}
		return nil
	})
}

// cuts cuts the second region off, then the first, then both.
func cuts(ctx context.Context, wires [2]*rig.Wire) (events []string) {
	start := time.Now()
	wait := func(d time.Duration) bool {
		select {
		case <-ctx.Done():
			return false
		case <-time.After(d):
			return true
		}
	}
	for i := 0; wait(2 * time.Second); i++ {
		which := [][]int{{1}, {0}, {0, 1}}[i%3]
		for _, w := range which {
			wires[w].Cut(true)
		}
		from := time.Since(start).Seconds()
		wait(1500 * time.Millisecond)
		for _, w := range which {
			wires[w].Cut(false)
		}
		events = append(events, fmt.Sprintf("%.1fs to %.1fs: regions %s cut off", from, time.Since(start).Seconds(), strings.Trim(fmt.Sprint(which), "[]")))
	}
	return events
}
