package decision

import (
	"fmt"
	"time"

	"github.com/Siddhesh-source/seki/internal/algorithm"
	"github.com/Siddhesh-source/seki/internal/policy"
)

// Step is a request that somebody might send, once or several times at once.
type Step struct {
	After       int64             `json:"after_ms"` // the start, never before the step above
	Descriptors map[string]string `json:"descriptors"`
	Credential  string            `json:"credential,omitempty"`
	Cost        int64             `json:"cost,omitempty"`  // 1 if not set
	Times       int               `json:"times,omitempty"` // 1 if not set
}

// Simulated is what would happen to a step.
type Simulated struct {
	Allowed int    `json:"allowed"`
	Refused int    `json:"refused"`
	Policy  string `json:"policy_id,omitempty"` // the first that refused
}

// MaxSimulated is how many requests one simulation can have.
const MaxSimulated = 100_000

// Simulate answers requests in memory, from an empty state. No backend and no
// caller notices.
func Simulate(p *policy.Compiled, start time.Time, steps []Step) ([]Simulated, error) {
	states := map[string]*algorithm.Model{}
	out := make([]Simulated, len(steps))
	total, last := 0, int64(0)
	for i, s := range steps {
		cost, times := max(1, s.Cost), max(1, s.Times)
		if total += times; total > MaxSimulated || times > MaxSimulated {
			return nil, fmt.Errorf("%w: at most %d requests", policy.ErrInvalid, MaxSimulated)
		}
		if s.After < last || s.After > int64(366*24*time.Hour/time.Millisecond) || s.Cost < 0 || s.Times < 0 {
			return nil, fmt.Errorf("%w: step %d goes back in time, beyond a year, or has a negative number", policy.ErrInvalid, i+1)
		}
		last = s.After
		applied, err := p.Match(s.Descriptors, s.Credential)
		if err != nil {
			return nil, fmt.Errorf("step %d: %w", i+1, err)
		}
		now := start.UnixMicro() + s.After*1000
		for range times {
			refused, err := simulate(states, applied, cost, now)
			if err != nil {
				return nil, fmt.Errorf("step %d: %w", i+1, err)
			}
			if refused != "" || len(applied) == 0 && !p.NoPolicyAllows() {
				out[i].Refused++
				if out[i].Policy == "" {
					out[i].Policy = refused
				}
			} else {
				out[i].Allowed++
			}
		}
	}
	return out, nil
}

// simulate counts on all limits or on none, and names the first that refuses.
func simulate(states map[string]*algorithm.Model, applied []policy.Applied, cost, now int64) (refused string, _ error) {
	for _, counts := range []bool{false, true} {
		for _, a := range applied {
			if a.Exempt {
				continue
			}
			name := a.Key + ":" + a.Limit.Tag()
			if states[name] == nil {
				states[name] = &algorithm.Model{}
			}
			do := states[name].Look
			if counts {
				do = states[name].Take
			}
			d, err := do(a.Limit, cost, now)
			if err != nil {
				return "", err
			}
			if !d.Allowed {
				return a.Policy.ID, nil
			}
		}
	}
	return "", nil
}
