package policy

import (
	"cmp"
	"fmt"
	"math"
	"strconv"
	"time"
)

// Adaptive lets a limit follow a signal of the service behind it. The limit of
// the policy is the ceiling.
type Adaptive struct {
	Target  float64  `json:"target"`          // of the signal, for which high is bad
	Floor   float64  `json:"floor"`           // the smallest share of the limit
	Default float64  `json:"default"`         // the share while there are no fresh signals
	Pause   Duration `json:"pause,omitempty"` // between two changes, 5s if not set
	Stale   Duration `json:"stale,omitempty"` // when signals are old, six pauses if not set
	Fixed   float64  `json:"fixed,omitempty"` // a person has decided: this share, whatever the signals say
}

// Times returns the pause and when signals are old.
func (a *Adaptive) Times() (pause, stale time.Duration) {
	pause = cmp.Or(time.Duration(a.Pause), 5*time.Second)
	return pause, cmp.Or(time.Duration(a.Stale), 6*pause)
}

func (p *Policy) checkAdaptive(rules []rule, bad func(string, string, ...any)) {
	a := p.Adaptive
	if a == nil {
		return
	}
	if p.Profile != Standard {
		bad("ADAPTIVE_NEEDS_STANDARD", "an adaptive limit needs the profile standard")
	}
	if !(a.Target > 0) || math.IsInf(a.Target, 0) {
		bad("BAD_ADAPTIVE", "the target of the signal is above 0")
	}
	if !(a.Floor >= .001 && a.Floor <= a.Default && a.Default <= 1) || !(a.Fixed == 0 || a.Fixed >= a.Floor && a.Fixed <= 1) {
		bad("BAD_ADAPTIVE", "shares are from 0.001 to 1, and neither default nor fixed is below floor")
		return
	}
	if pause, stale := a.Times(); pause < time.Second || pause > time.Hour || stale < 2*pause || stale > 24*time.Hour {
		bad("BAD_ADAPTIVE", "a pause is from 1s to 1h, and signals get old after at least two pauses and at most 24h")
	}
	for _, r := range rules {
		if r.exempt || r.limit.Validate() != nil {
			continue
		}
		err := r.limit.Shares()
		if err == nil {
			_, err = r.limit.Share(a.Floor)
		}
		if err != nil {
			bad("BAD_LIMIT", "the adaptive limit: %v", err)
		}
	}
}

// Signals names the place of the signals for an adaptive policy.
func (c *Compiled) Signals(p *Policy) string {
	parts := []string{"signals", c.set.Namespace, p.ID}
	if c.shadow != 0 {
		parts = append(parts, strconv.FormatInt(c.shadow, 10))
	}
	return "seki:{" + c.digest(parts) + "}:a"
}

// AdaptivePolicy finds a policy that follows signals.
func (c *Compiled) AdaptivePolicy(id string) (*Policy, error) {
	for _, p := range c.policies {
		if p.ID == id && p.Adaptive != nil {
			return p.Policy, nil
		}
	}
	return nil, fmt.Errorf("%w: no adaptive policy has this id", ErrInvalid)
}
