package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/Siddhesh-source/seki/internal/evidence"
	"github.com/Siddhesh-source/seki/internal/load"
	"github.com/Siddhesh-source/seki/internal/rig"
	pb "github.com/Siddhesh-source/seki/sdk/go/sekiv1"
)

// strangers is what happened while one namespace asked for millions of users
// that nobody had seen before.
type strangers struct {
	Asked         int64            `json:"asked"`
	Seconds       float64          `json:"seconds"`
	Reasons       map[string]int64 `json:"reasons"`
	KnownRefused  int              `json:"known_callers_still_refused"` // of 1,000 that had used up their limit
	RedisMB       [2]float64       `json:"redis_mb"`                    // before and after
	RedisKeys     [2]int64         `json:"redis_keys"`
	NodeMB        float64          `json:"most_node_memory_mb"`
	Goroutines    float64          `json:"most_goroutines"`
	QuietBefore   load.Report      `json:"other_namespace_before"`
	QuietMeantime []load.Report    `json:"other_namespace_meanwhile"`
}

const known, small = 1000, 5

// meet runs scenario A10. It has no target; the raw output is the evidence.
func meet(ctx context.Context, o options, n int, commit string) error {
	r, err := rig.New(ctx, map[string]string{"loud": rig.Policy("loud", small), "quiet": rig.Policy("quiet", 100_000)})
	if err != nil {
		return err
	}
	defer r.Close()
	r.Redis = []string{o.redis}
	db := redis.NewClient(&redis.Options{Addr: o.redis})
	defer db.Close()
	if err := db.FlushDB(ctx).Err(); err != nil { // the benchmark's own Redis
		return err
	}
	return r.With(ctx, 1, 4, func(nodes *rig.Nodes) error {
		out := strangers{Reasons: map[string]int64{}}
		quiet := func() (load.Report, error) {
			l, err := load.Run(ctx, load.Plan{Rate: 500, Duration: 5 * time.Second, Workers: 64, Timeout: timeout}, nil, nodes.Ask("quiet", 1000))
			if err == nil && l.Admitted != l.Sent {
				err = fmt.Errorf("the other namespace lost %d of %d", l.Sent-l.Admitted, l.Sent)
			}
			return l, err
		}
		for range small {
			if got, err := batches(ctx, nodes, "known", known); err != nil || got["REASON_WITHIN_QUOTA"] != known {
				return errors.Join(fmt.Errorf("known callers: %v", got), err)
			}
		}
		var err error
		if _, err = quiet(); err != nil { // creates its keys
			return err
		}
		if out.QuietBefore, err = quiet(); err != nil {
			return err
		}
		if out.RedisMB[0], out.RedisKeys[0], err = size(ctx, db); err != nil {
			return err
		}

		watched, stop := context.WithCancel(ctx)
		most := make(chan [2]float64, 1)
		go func() { most <- watch(watched, nodes.Admin[0]) }()
		start := time.Now()
		flooded := make(chan error, 1)
		go func() {
			var err error
			out.Reasons, err = batches(ctx, nodes, "stranger", n)
			out.Seconds = time.Since(start).Seconds()
			flooded <- err
		}()
		for running := true; running; {
			l, err := quiet()
			if err != nil {
				stop()
				return errors.Join(err, <-flooded)
			}
			out.QuietMeantime = append(out.QuietMeantime, l)
			select {
			case err = <-flooded:
				if err != nil {
					stop()
					return err
				}
				running = false
			default:
			}
		}
		stop()
		m := <-most
		out.Asked, out.Goroutines, out.NodeMB = int64(n), m[0], m[1]/(1<<20)
		if out.RedisMB[1], out.RedisKeys[1], err = size(ctx, db); err != nil {
			return err
		}
		got, err := batches(ctx, nodes, "known", known)
		if err != nil {
			return err
		}
		out.KnownRefused = int(got["REASON_QUOTA_EXCEEDED"])
		if err := evidence.Write(os.Stdout, out); err != nil || commit == "" {
			return err
		}
		return evidence.SaveRaw("new-keys", out)
	})
}

// batches asks once for each of n users, and counts the reasons.
func batches(ctx context.Context, nodes *rig.Nodes, name string, n int) (map[string]int64, error) {
	const size, together = 100, 4
	var mu sync.Mutex
	reasons := map[string]int64{}
	var failed error
	var next atomic.Int64
	var wg sync.WaitGroup
	for range together {
		wg.Go(func() {
			for ctx.Err() == nil {
				b := int(next.Add(1) - 1)
				if b*size >= n {
					return
				}
				q := &pb.DecideBatchRequest{}
				for i := b * size; i < min(n, (b+1)*size); i++ {
					q.Items = append(q.Items, &pb.DecideRequest{Namespace: "loud", Descriptors: map[string]string{"user": fmt.Sprint(name, i)}})
				}
				a, err := nodes.Client(b).DecideBatch(nodes.Sign(ctx), q)
				mu.Lock()
				failed = errors.Join(failed, err)
				for _, r := range a.GetResults() {
					if d := r.GetDecision(); d != nil {
						reasons[d.Reason.String()]++
					} else {
						reasons[r.GetError().GetCode()]++
					}
				}
				mu.Unlock()
				if err != nil {
					return
				}
			}
		})
	}
	wg.Wait()
	return reasons, errors.Join(failed, ctx.Err())
}

func size(ctx context.Context, db *redis.Client) (mb float64, keys int64, err error) {
	info, err := db.Info(ctx, "memory").Result()
	if err != nil {
		return 0, 0, err
	}
	for line := range strings.Lines(info) {
		if v, ok := strings.CutPrefix(line, "used_memory:"); ok {
			if _, err := fmt.Sscan(v, &mb); err != nil {
				return 0, 0, err
			}
		}
	}
	keys, err = db.DBSize(ctx).Result()
	return mb / (1 << 20), keys, err
}
