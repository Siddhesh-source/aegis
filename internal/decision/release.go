package decision

import (
	"context"
	"fmt"
	"time"

	"github.com/Siddhesh-source/seki/internal/resilience"
)

// Release is what a namespace runs: its active policies, and maybe a trial of
// other ones. It never changes, so a request sees one release from start to
// end.
type Release struct {
	Version int64 // 0 for policies from a file
	Engine  *Engine
	Trial   *Trial // may be nil

	// Confirmed is when the control plane last said that this is the newest
	// release. It is nil for policies from a file, which do not get old.
	Confirmed func() time.Time
}

var errOld = fmt.Errorf("%w: the policies are older than their max_age", resilience.ErrAway)

func (r *Release) old(e *Engine) bool {
	most := e.policies.MaxAge()
	return r.Confirmed != nil && most > 0 && time.Since(r.Confirmed()) > most
}

// Trial is a version that is not active yet. As a shadow it counts in keys of
// its own and refuses nobody. As a canary it decides for some callers.
type Trial struct {
	Version int64
	Engine  *Engine
	Shadow  bool
	By      string // a canary goes by the value of this descriptor
	Share   int    // of 10,000 values

	// Saw gets what a shadow would have decided. It may be nil.
	Saw func(enforced, hypothetical Decision, err error)
}

// maxShadows is how many shadow decisions may be under way in a namespace.
// More are left out: they must not hold up the real ones.
const maxShadows = 64

// Plan checks a request against the version that applies to its caller.
func (r *Release) Plan(q Request) (*Plan, error) {
	e, version := r.Engine, r.Version
	t := r.Trial
	if t != nil && !t.Shadow {
		if place, ok := t.Engine.policies.Cohort(t.By, q.Descriptors[t.By], t.Version); ok && place < t.Share {
			e, version = t.Engine, t.Version
		}
	}
	p, err := e.Plan(q)
	if err != nil {
		return nil, err
	}
	p.version, p.old = version, len(p.parts) > 0 && r.old(e)
	if t != nil && t.Shadow {
		p.trial, p.asked = t, q
	}
	return p, nil
}

// Decide counts. Call it once.
func (p *Plan) Decide(ctx context.Context) (Decision, error) {
	d, err := p.decide(ctx)
	if err != nil {
		return d, err
	}
	d.Version = p.version
	if p.trial != nil {
		p.trial.shadow(ctx, p.asked, d)
	}
	return d, nil
}

// shadow decides once more, for the record only. Nobody waits for it.
func (t *Trial) shadow(ctx context.Context, q Request, enforced Decision) {
	select {
	case t.Engine.shadows <- struct{}{}:
	default:
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
	go func() {
		defer func() { <-t.Engine.shadows }()
		defer cancel()
		d, err := t.Engine.Decide(ctx, q)
		d.Version = t.Version
		if t.Saw != nil {
			t.Saw(enforced, d, err)
		}
	}()
}

// Inherit keeps what the engine before it knows only in memory: a new version
// must not hand out fresh limits during an outage, or a fresh budget of keys.
func (e *Engine) Inherit(old *Engine) {
	e.local = old.local
	limit, window := e.policies.NewKeys()
	if l, w := old.policies.NewKeys(); l == limit && w == window {
		e.fresh = old.fresh
	}
}
