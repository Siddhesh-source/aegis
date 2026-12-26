package decision

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/Siddhesh-source/seki/internal/algorithm"
	"github.com/Siddhesh-source/seki/internal/policy"
	"github.com/Siddhesh-source/seki/internal/resilience"
	"github.com/Siddhesh-source/seki/internal/storage"
)

// lost is a backend that is away, or answers what a test wants.
type lost struct {
	storage.Backend
	profile policy.Profile
	answer  *algorithm.Answer
	back    int // answers given back
}

func (l *lost) Profile() policy.Profile { return l.profile }
func (l *lost) OnePartition() bool      { return false }
func (l *lost) Decide(_ context.Context, r algorithm.Request) (algorithm.Answer, error) {
	if l.answer == nil {
		return algorithm.Answer{}, fmt.Errorf("%w: test", resilience.ErrAway)
	}
	a := *l.answer
	for range r.Counts {
		a.Limits = append(a.Limits, algorithm.Decision{Allowed: a.Allowed, Retry: 5})
	}
	return a, nil
}
func (l *lost) GiveBack(context.Context, algorithm.Request, algorithm.Answer) (bool, error) {
	l.back++
	return true, nil
}

func rule(id, profile, accounting, failure string) string {
	return fmt.Sprintf(`{"id":%q,"match":{"u":"*"},"algorithm":{"type":"sliding_window_log","limit":10,"window":"1h"},
		"profile":%q,"accounting":%q,"on_failure":%s}`, id, profile, accounting, failure)
}

const (
	opened = `{"mode":"open"}`
	closed = `{"mode":"closed"}`
	local  = `{"mode":"local","share":0.35}`
)

func TestFailureModes(t *testing.T) {
	ask := Request{Descriptors: map[string]string{"u": "1"}}
	for name, c := range map[string]struct {
		policies []string
		allowed  int // of ten requests
	}{
		"open":             {[]string{rule("a", "standard", "atomic", opened)}, 10},
		"closed":           {[]string{rule("a", "standard", "atomic", closed)}, 0},
		"local":            {[]string{rule("a", "standard", "atomic", local)}, 3},
		"open and closed":  {[]string{rule("a", "standard", "atomic", opened), rule("b", "standard", "atomic", closed)}, 0},
		"open and local":   {[]string{rule("a", "standard", "atomic", opened), rule("b", "standard", "atomic", local)}, 3},
		"local and closed": {[]string{rule("a", "standard", "atomic", local), rule("b", "standard", "atomic", closed)}, 0},
	} {
		e := engine(t, "shop", &lost{profile: policy.Standard}, c.policies...)
		allowed := 0
		for range 10 {
			d := decide(t, e, ask)
			if !d.Degraded || d.Reason != Unavailable || d.Cause == nil || len(d.Limits) != len(c.policies) {
				t.Fatalf("%s: got %+v", name, d)
			}
			for _, l := range d.Limits {
				if !l.Degraded || l.Policy == "" || !l.Allowed && l.Retry == 0 {
					t.Errorf("%s: got %+v", name, l)
				}
			}
			if d.Allowed {
				allowed++
			}
		}
		if allowed != c.allowed {
			t.Errorf("%s: allowed %d of 10, want %d", name, allowed, c.allowed)
		}
	}
}

// A strict policy never decides alone, even if it got past the validation.
func TestStrictStaysClosed(t *testing.T) {
	for _, mode := range []policy.OnFailure{{Mode: "open"}, {Mode: "local", Share: 1}} {
		e := engine(t, "shop", &lost{profile: policy.Strict}, rule("a", "strict", "atomic", closed))
		p, err := e.Plan(Request{Descriptors: map[string]string{"u": "1"}, Cost: 1})
		if err != nil {
			t.Fatal(err)
		}
		p.counted[0].Policy.OnFailure = mode
		if d, err := p.Decide(t.Context()); err != nil || d.Allowed || !d.Degraded {
			t.Errorf("%s: got %+v %v", mode.Mode, d, err)
		}
	}
}

// One backend is there and the other is not.
func TestHalfAnOutage(t *testing.T) {
	for name, c := range map[string]struct {
		allows  bool // the backend that is there
		mode    string
		allowed bool
		reason  Reason
		back    int
	}{
		"both allow":        {true, opened, true, Unavailable, 0},
		"closed gives back": {true, closed, false, Unavailable, 1},
		"a used-up quota":   {false, opened, false, QuotaExceeded, 0},
		"both refuse":       {false, closed, false, QuotaExceeded, 0},
	} {
		there := &lost{profile: policy.Strict, answer: &algorithm.Answer{Allowed: c.allows}}
		away := &lost{profile: policy.Standard}
		s := &policy.Set{Namespace: "shop"}
		for _, text := range []string{rule("there", "strict", "compensated", closed), rule("away", "standard", "compensated", c.mode)} {
			s.Policies = append(s.Policies, parse(t, text))
		}
		p, problems := policy.Compile(s, Offers(there, away), []byte("0123456789abcdef0123456789abcdef"))
		if len(problems) > 0 {
			t.Fatal(problems)
		}
		d := decide(t, New(p, there, away), Request{Descriptors: map[string]string{"u": "1"}})
		if d.Allowed != c.allowed || d.Reason != c.reason || !d.Degraded || there.back != c.back {
			t.Errorf("%s: got %+v, %d given back", name, d, there.back)
		}
	}
}

func parse(t *testing.T, text string) policy.Policy {
	t.Helper()
	s, err := policy.Parse(strings.NewReader(`{"namespace":"shop","policies":[` + text + `]}`))
	if err != nil {
		t.Fatal(err)
	}
	return s.Policies[0]
}

// Only a gate may say that a backend is away. Everything else stays an error.
func TestOtherErrorsAreNoDecision(t *testing.T) {
	e := engine(t, "shop", busy{&lost{profile: policy.Standard}}, rule("a", "standard", "atomic", opened))
	if d, err := e.Decide(t.Context(), Request{Descriptors: map[string]string{"u": "1"}, Cost: 1}); !errors.Is(err, resilience.ErrBusy) || d.Allowed {
		t.Errorf("got %+v %v", d, err)
	}
}

type busy struct{ *lost }

func (busy) Decide(context.Context, algorithm.Request) (algorithm.Answer, error) {
	return algorithm.Answer{}, resilience.ErrBusy
}
