package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"sync"
	"time"

	"github.com/Siddhesh-source/seki/internal/load"
	"github.com/Siddhesh-source/seki/internal/rig"
)

// outage is one run of B10 and B12.
type outage struct {
	Load     load.Report `json:"load"`
	Hanging  int         `json:"answers_while_hanging"`
	Degraded int         `json:"degraded"`
	WorstMS  float64     `json:"worst_while_hanging_ms"`
	Recovery float64     `json:"recovery_seconds"`
}

type seen struct {
	due, done time.Time
	degraded  bool
}

// outages lets Redis hang under half the load of B06, and return.
func outages(ctx context.Context, o options, save saver) error {
	const rate = 5500
	r, err := rig.New(ctx, map[string]string{"bench": rig.Policy("bench", 1000)})
	if err != nil {
		return err
	}
	defer r.Close()
	r.Redis = []string{o.redis}
	var all []outage
	var worst, recovery []float64
	for range o.runs {
		err := r.With(ctx, 1, 4, func(n *rig.Nodes) error {
			ask := n.Ask("bench", keys)
			if _, err := load.Run(ctx, load.Plan{Rate: rate, Duration: o.step / 2, Workers: workers, Timeout: timeout}, nil, ask); err != nil { // warm
				return err
			}
			got, err := hang(ctx, o, rate, ask)
			if err != nil {
				return err
			}
			all, worst, recovery = append(all, got), append(worst, got.WorstMS), append(recovery, got.Recovery)
			return nil
		})
		if err != nil {
			return err
		}
	}
	if err := save("B10", rate, worst, all); err != nil {
		return err
	}
	return save("B12", rate, recovery, all)
}

func hang(ctx context.Context, o options, rate int, ask func(context.Context, int) (load.Answer, error)) (out outage, err error) {
	var mu sync.Mutex
	var answers []seen
	var stopped, back, returned time.Time // before "pause", before and after "unpause"
	broken := make(chan error, 1)
	go func() {
		broken <- func() error {
			time.Sleep(o.step)
			stopped = time.Now()
			if err := docker(ctx, "pause", o.container); err != nil {
				return err
			}
			time.Sleep(o.step)
			back = time.Now()
			err := docker(context.WithoutCancel(ctx), "unpause", o.container) // never leave it hanging
			returned = time.Now()
			return err
		}()
	}()
	out.Load, err = load.Run(ctx, load.Plan{Rate: rate, Duration: 4 * o.step, Workers: workers, Timeout: timeout,
		Each: func(due, done time.Time, a load.Answer, err error) {
			mu.Lock()
			defer mu.Unlock()
			answers = append(answers, seen{due, done, a.Degraded || err != nil})
		}}, nil, ask)
	if err := errors.Join(<-broken, err); err != nil {
		return out, err
	}
	last := back
	for _, a := range answers {
		if a.due.After(stopped) && a.due.Before(returned) {
			out.Hanging++
			out.WorstMS = max(out.WorstMS, float64(a.done.Sub(a.due))/1e6)
		}
		if a.degraded {
			out.Degraded++
			if a.done.After(last) {
				last = a.done
			}
		}
	}
	out.Recovery = last.Sub(back).Seconds()
	if out.Load.Failed > 0 {
		return out, fmt.Errorf("%w: %d of %d: %v", errNoDecision, out.Load.Failed, out.Load.Sent, out.Load.Failures)
	}
	if out.Degraded < out.Hanging/2 || out.Recovery >= (2*o.step-time.Second).Seconds() {
		return out, fmt.Errorf("redis did not hang, or did not return: %+v", out)
	}
	return out, nil
}

func docker(ctx context.Context, args ...string) error {
	c := exec.CommandContext(ctx, "docker", args...)
	c.Stderr = os.Stderr
	return c.Run()
}
