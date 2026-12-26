package decision

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/Siddhesh-source/seki/internal/policy"
	"github.com/Siddhesh-source/seki/internal/storage"
	"github.com/Siddhesh-source/seki/internal/testenv"
)

func (r *Release) ask(t *testing.T, user string) Decision {
	t.Helper()
	p, err := r.Plan(Request{Descriptors: map[string]string{"user": user}, Cost: 1})
	if err != nil {
		t.Fatal(err)
	}
	d, err := p.Decide(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return d
}

// Scenario A16: a shadow counts apart and refuses nobody. A canary decides for
// a fixed share of callers, who stay in it while it grows.
func TestTrials(t *testing.T) {
	b := open(t, storage.RedisOptions{Addrs: []string{testenv.Redis(t).Addr}})
	active := engine(t, "shop", b, one("p", `{"user":"*"}`, "", "atomic", 5))
	trial := engine(t, "shop", b, one("p", `{"user":"*"}`, "", "atomic", 1))
	trial.Inherit(active)

	shadow := engine(t, "shop", b, one("p", `{"user":"*"}`, "", "atomic", 1))
	shadow.policies = shadow.policies.Shadow(2)
	saw := make(chan Decision, 3)
	r := &Release{Version: 1, Engine: active, Trial: &Trial{Version: 2, Engine: shadow, Shadow: true,
		Saw: func(enforced, d Decision, err error) {
			if err != nil || enforced.Version != 1 || d.Version != 2 {
				t.Errorf("the shadow of %+v is %+v %v", enforced, d, err)
			}
			saw <- d
		}}}
	refused := 0
	for i := range 3 {
		if d := r.ask(t, "alice"); !d.Allowed || d.Version != 1 || d.Limits[0].Remaining != int64(4-i) {
			t.Errorf("request %d beside a shadow: %+v", i, d)
		}
		if d := <-saw; !d.Allowed {
			refused++
		}
	}
	if refused != 2 {
		t.Errorf("the shadow would have refused %d of 3, want 2", refused)
	}

	in := map[string]bool{}
	for _, share := range []int{0, 1000, 5000, 10_000} {
		r := &Release{Version: 1, Engine: active, Trial: &Trial{Version: 2, Engine: trial, By: "user", Share: share}}
		n := 0
		for i := range 200 {
			user := fmt.Sprint("user", i)
			p, err := r.Plan(Request{Descriptors: map[string]string{"user": user}, Cost: 1})
			if err != nil {
				t.Fatal(err)
			}
			if p.version == 2 {
				n++
			} else if in[user] {
				t.Errorf("%s left the canary when it grew to %d", user, share)
			}
			in[user] = p.version == 2
		}
		if share == 0 && n != 0 || share == 10_000 && n != 200 {
			t.Errorf("%d of 200 are in a share of %d", n, share)
		}
	}
	r.Trial = &Trial{Version: 2, Engine: trial, By: "user", Share: 10_000}
	if d := r.ask(t, "alice"); d.Allowed || d.Version != 2 {
		t.Errorf("the canary forgot what alice has used: %+v", d)
	}
}

// Policies that are too old stop deciding, and their failure mode takes over.
func TestOldPolicies(t *testing.T) {
	b := open(t, storage.RedisOptions{Addrs: []string{testenv.Redis(t).Addr}})
	s, err := policy.Parse(strings.NewReader(`{"namespace":"shop","max_age":"1m","policies":[` + one("p", `{"user":"*"}`, "", "atomic", 5) + `]}`))
	if err != nil {
		t.Fatal(err)
	}
	c, problems := policy.Compile(s, Offers(b), []byte("0123456789abcdef0123456789abcdef"))
	if len(problems) > 0 {
		t.Fatal(problems)
	}
	confirmed := time.Now()
	r := &Release{Version: 1, Engine: New(c, b), Confirmed: func() time.Time { return confirmed }}
	if d := r.ask(t, "alice"); !d.Allowed || d.Degraded {
		t.Errorf("with new policies: %+v", d)
	}
	confirmed = confirmed.Add(-2 * time.Minute)
	if d := r.ask(t, "alice"); d.Allowed || !d.Degraded || d.Reason != Unavailable {
		t.Errorf("with old policies: %+v", d)
	}
}
