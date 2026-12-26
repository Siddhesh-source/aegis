package policy

import (
	"cmp"

	"github.com/Siddhesh-source/seki/internal/algorithm"
)

// Shares divides one limit among the values of a descriptor, such as tenants
// or classes of traffic. They count together, and compete by weight.
type Shares struct {
	By      string            `json:"by"`
	Members map[string]Member `json:"members,omitempty"` // others have the weight 1 and no reserve
}

// Member is one value of the descriptor.
type Member struct {
	Weight  float64 `json:"weight,omitempty"`  // 1 if not set
	Reserve float64 `json:"reserve,omitempty"` // a part of the limit that nobody else gets, also while it is unused
}

// Competitor is who asks for a part of a limit.
type Competitor struct {
	ID       string // a hash
	Weight   float64
	Reserve  float64
	Reserved float64 // by all members together
}

func (s *Set) checkShares(p *Policy, rules []rule, bad func(string, string, ...any)) {
	if p.Shares == nil {
		return
	}
	if p.Match[p.Shares.By] != anyValue || p.Partition == p.Shares.By {
		bad("BAD_SHARES", `shares are by a descriptor that match has as "*", and that is not the partition`)
	}
	if p.Profile != Standard || len(p.Rules) > 0 {
		bad("BAD_SHARES", "shares need the profile standard, and one limit without rules")
	}
	for _, r := range rules {
		l := r.limit
		refills := l.Kind == algorithm.GCRA || l.Kind == algorithm.TokenBucket || l.Kind == algorithm.LeakyBucket
		if !refills || float64(l.Burst)*float64(l.Period) < float64(l.Count)*1e6 {
			bad("BAD_SHARES", "shares need a limit that refills, with a burst of at least what refills in a second")
		}
	}
	if len(p.Shares.Members) > MaxRules {
		bad("TOO_MANY", "at most %d members with numbers of their own", MaxRules)
	}
	reserved := 0.0
	for name, m := range p.Shares.Members {
		if v, err := s.canonical(p.Shares.By, name); err != nil || v != name {
			bad("BAD_SHARES", "a member is not written as the value that counts")
		}
		if w := cmp.Or(m.Weight, 1); !(w >= .001 && w <= 1000) || !(m.Reserve >= 0 && m.Reserve <= 1) {
			bad("BAD_SHARES", "a weight is from 0.001 to 1000, and a reserve from 0 to 1")
		}
		reserved += m.Reserve
	}
	if reserved > 1 {
		bad("BAD_SHARES", "the reserves are more than the limit")
	}
}

// competitor finds out who asks. It is nil if the policy has no shares.
func (c *Compiled) competitor(p *Policy, values map[string]string) *Competitor {
	if p.Shares == nil {
		return nil
	}
	who := values[p.Shares.By]
	m := p.Shares.Members[who]
	a := &Competitor{ID: c.digest([]string{"member", p.ID, who}), Weight: cmp.Or(m.Weight, 1), Reserve: m.Reserve}
	for _, m := range p.Shares.Members {
		a.Reserved += m.Reserve
	}
	return a
}
