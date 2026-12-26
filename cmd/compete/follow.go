package main

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/Siddhesh-source/seki/internal/load"
	"github.com/Siddhesh-source/seki/internal/rig"
	pb "github.com/Siddhesh-source/seki/sdk/go/sekiv1"
)

const (
	most    = 200 // requests a second that a service can do when it is well
	offered = 2 * most
	inTime  = 250 * time.Millisecond // later nobody waits for the answer any more
	longest = time.Second            // work that can wait; more is turned away
)

// fixed are the limits that compete with the adaptive one, in percent of most.
// Each has a service of its own.
var fixed = []int{45, 50, 55, 60, 70, 80, 90, 100}

func servicePolicies() []string {
	const text = `{"id":"%[1]s","match":{"%[1]s":"*"},"algorithm":{"type":"token_bucket","limit":%[2]d,"window":"1s","burst":%[3]d},"profile":"standard","accounting":"compensated","on_failure":{"mode":"closed"}%[4]s}`
	all := []string{fmt.Sprintf(text, "adaptive", most, 10, `,"adaptive":{"target":50,"floor":0.2,"default":0.5,"pause":"1s","stale":"5s"}`)}
	for _, percent := range fixed {
		all = append(all, fmt.Sprintf(text, fmt.Sprint("fixed", percent), most*percent/100, 10*percent/100, ""))
	}
	return all
}

// service does one thing after the other. Its capacity falls by half for the
// middle third of a run.
type service struct {
	mu    sync.Mutex
	free  time.Time     // when it has done all it accepted
	worst time.Duration // since the last signal

	InTime int `json:"in_time"`
	Late   int `json:"late"` // done, but for nobody
	Turned int `json:"turned_away"`
}

func (s *service) take(now time.Time, rate float64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.free.Before(now) {
		s.free = now
	}
	if s.free.Sub(now) > longest {
		s.Turned++
		s.worst = max(s.worst, s.free.Sub(now))
		return
	}
	s.free = s.free.Add(time.Duration(float64(time.Second) / rate))
	took := s.free.Sub(now)
	s.worst = max(s.worst, took)
	if took <= inTime {
		s.InTime++
	} else {
		s.Late++
	}
}

func (s *service) signal() float64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	worst := s.worst
	s.worst = 0
	return worst.Seconds() * 1000
}

// followed is one run of B22.
type followed struct {
	Gain     float64             `json:"goodput_against_the_best_fixed_limit"`
	Best     string              `json:"best_fixed_limit"`
	Services map[string]*service `json:"services"`
	Shares   []float64           `json:"share_every_second"`
	Lost     int                 `json:"lost_signals"` // the next one comes soon
	Report   load.Report         `json:"report"`
}

func follow(ctx context.Context, o options, n *rig.Nodes) (f followed, err error) {
	names := []string{"adaptive"}
	for _, percent := range fixed {
		names = append(names, fmt.Sprint("fixed", percent))
	}
	f.Services = map[string]*service{}
	for _, name := range names {
		f.Services[name] = &service{}
	}
	round, start := fmt.Sprint(time.Now().UnixNano()), time.Now()
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	told := make(chan error, 1)
	go func() {
		told <- func() error {
			for i := 0; ; i++ {
				select {
				case <-ctx.Done():
					return nil
				case <-time.After(100 * time.Millisecond):
				}
				got, err := n.Signals[i%2].ReportSignal(n.Sign(ctx), &pb.ReportSignalRequest{PolicyId: "adaptive", Value: f.Services["adaptive"].signal()})
				switch {
				case ctx.Err() != nil:
					return nil
				case status.Code(err) == codes.Unavailable:
					f.Lost++
				case err != nil:
					return err
				}
				if i%10 == 0 && err == nil {
					f.Shares = append(f.Shares, got.GetShare())
				}
			}
		}()
	}()
	f.Report, err = load.Run(ctx, load.Plan{Rate: offered * len(names), Duration: o.follow, Workers: workers, Timeout: time.Second}, nil,
		func(ctx context.Context, i int) (load.Answer, error) {
			name := names[i%len(names)]
			d, err := n.Client(i/len(names)).Decide(n.Sign(ctx), &pb.DecideRequest{Descriptors: map[string]string{name: round}})
			if err != nil {
				return load.Answer{}, err
			}
			if d.Allowed {
				now, rate := time.Now(), float64(most)
				if third := now.Sub(start) * 3 / o.follow; third == 1 {
					rate /= 2
				}
				f.Services[name].take(now, rate)
			}
			return load.Answer{Admitted: d.Allowed}, nil
		})
	stop()
	if err := errors.Join(err, <-told); err != nil {
		return f, err
	}
	if f.Report.Failed > 0 {
		return f, fmt.Errorf("%d requests failed: %v", f.Report.Failed, f.Report.Failures)
	}
	best := 0
	for _, name := range names[1:] {
		if s := f.Services[name]; s.InTime > best {
			best, f.Best = s.InTime, name
		}
	}
	f.Gain = float64(f.Services["adaptive"].InTime) / float64(best)
	return f, nil
}
