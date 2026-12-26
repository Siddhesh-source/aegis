package main

import (
	"bufio"
	"context"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/Siddhesh-source/seki/internal/load"
	"github.com/Siddhesh-source/seki/internal/rig"
)

// A node of four cores is rated for the 10,000 decisions a second of B06, so a
// core is rated for a quarter of that. The node of B11 has one core: then the
// rig can send ten times as much from the same machine.
const (
	rated    = 2500
	deadline = 50 * time.Millisecond // as in the objective for availability
)

// flood is one run of B11.
type flood struct {
	Rated      load.Report `json:"rated"`
	Flood      load.Report `json:"flood"`
	After      load.Report `json:"after"`
	InTime     [3]float64  `json:"decisions_in_time_a_second"` // rated, flood, after
	Goroutines float64     `json:"most_goroutines"`
	MemoryMB   float64     `json:"most_memory_mb"`
}

// floods sends ten times the rated load, and then the rated load again.
func floods(ctx context.Context, o options, save saver) error {
	r, err := rig.New(ctx, map[string]string{"bench": rig.Policy("bench", 1000)})
	if err != nil {
		return err
	}
	defer r.Close()
	r.Redis = []string{o.redis}
	var all []flood
	var goodput []float64
	for range o.runs {
		err := r.With(ctx, 1, 1, func(n *rig.Nodes) error {
			var f flood
			measure := func(rate, i int) (load.Report, error) {
				var good atomic.Int64
				l, err := load.Run(ctx, load.Plan{Rate: rate, Duration: o.step, Workers: workers, Timeout: timeout,
					Each: func(due, done time.Time, a load.Answer, err error) {
						if err == nil && !a.Degraded && done.Sub(due) <= deadline {
							good.Add(1)
						}
					}}, nil, n.Ask("bench", keys))
				f.InTime[i] = float64(good.Load()) / l.Seconds
				return l, err
			}
			if _, err := measure(rated, 0); err != nil { // warm
				return err
			}
			var err error
			if f.Rated, err = measure(rated, 0); err != nil {
				return err
			}
			watched, stop := context.WithCancel(ctx)
			most := make(chan [2]float64, 1)
			go func() { most <- watch(watched, n.Admin[0]) }()
			f.Flood, err = measure(10*rated, 1)
			stop()
			m := <-most
			f.Goroutines, f.MemoryMB = m[0], m[1]/(1<<20)
			if err != nil {
				return err
			}
			if f.After, err = measure(rated, 2); err != nil {
				return err
			}
			all, goodput = append(all, f), append(goodput, f.InTime[1]/f.InTime[0])
			return nil
		})
		if err != nil {
			return err
		}
	}
	return save("B11", 10*rated, goodput, all)
}

// watch returns the most goroutines and bytes of memory that a node had.
func watch(ctx context.Context, admin string) (most [2]float64) {
	for ctx.Err() == nil {
		for i, name := range []string{"go_goroutines", "process_resident_memory_bytes"} {
			if v, err := metric(ctx, admin, name); err == nil {
				most[i] = max(most[i], v)
			}
		}
		time.Sleep(200 * time.Millisecond)
	}
	return most
}

func metric(ctx context.Context, admin, name string) (float64, error) {
	r, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+admin+"/metrics", nil)
	if err != nil {
		return 0, err
	}
	resp, err := http.DefaultClient.Do(r)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	for lines := bufio.NewScanner(resp.Body); lines.Scan(); {
		if v, ok := strings.CutPrefix(lines.Text(), name+" "); ok {
			return strconv.ParseFloat(v, 64)
		}
	}
	return 0, fmt.Errorf("no metric %s", name)
}
