package decision

import (
	"context"
	"time"

	"github.com/Siddhesh-source/seki/internal/fair"
	"github.com/Siddhesh-source/seki/internal/policy"
)

// Divide lets members of one limit compete by weight. Without it, whoever
// comes first gets the most.
func (e *Engine) Divide(s *fair.Shares) *Engine {
	e.fair = s
	return e
}

// decide asks first who has to wait for others, and then the limits.
func (p *Plan) decide(ctx context.Context) (Decision, error) {
	taken, no := p.compete(ctx)
	if no != nil {
		return *no, nil
	}
	d, err := p.count(ctx)
	if err != nil || !d.Allowed {
		p.yield(ctx, taken)
	}
	return d, err
}

// compete takes from the share of whoever asks. It returns a refusal if that is
// used up. Without an answer the limit itself decides, and its failure mode.
func (p *Plan) compete(ctx context.Context) (taken []fair.Ask, no *Decision) {
	if p.old {
		return nil, nil
	}
	for _, a := range p.counted {
		if a.Competitor == nil || p.engine.fair == nil {
			continue
		}
		c := a.Competitor
		ask := fair.Ask{Key: a.Key, Member: c.ID, Cost: p.cost, Weight: c.Weight, Reserve: c.Reserve, Reserved: c.Reserved, Limit: a.Limit}
		if p.id != "" { // the same request again gets the same answer
			ask.Memo = p.engine.policies.Record(a.Key, "share:"+a.Policy.ID+":"+p.id)
		}
		got, err := p.engine.fair.Take(ctx, ask)
		if err != nil {
			continue
		}
		if !got.Allowed {
			p.yield(ctx, taken)
			return nil, &Decision{Reason: QuotaExceeded, Limits: []Limit{refused(a, got)}}
		}
		taken = append(taken, ask)
	}
	return taken, nil
}

func refused(a policy.Applied, got fair.Answer) Limit {
	return Limit{Policy: a.Policy.ID, Rule: a.Rule, Capacity: a.Limit.Capacity(), Remaining: got.Left,
		Retry: got.Wait, Reset: got.Wait, At: time.Now(), Share: a.Share}
}

// yield gives back what was not used after all.
func (p *Plan) yield(ctx context.Context, taken []fair.Ask) {
	if len(taken) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
	defer cancel()
	for _, a := range taken {
		_ = p.engine.fair.Back(ctx, a) // the next round is soon
	}
}
