package decision

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Siddhesh-source/seki/internal/policy"
)

func TestSimulate(t *testing.T) {
	s, err := policy.Parse(strings.NewReader(`{"namespace":"shop","no_policy":"refuse","policies":[` +
		one("user", `{"user":"*"}`, "", "atomic", 3) + `,` + one("all", `{"shop":"*"}`, "", "atomic", 4) + `]}`))
	if err != nil {
		t.Fatal(err)
	}
	c, problems := policy.Compile(s, policy.Backend{Profiles: []policy.Profile{policy.Standard}}, []byte("0123456789abcdef0123456789abcdef"))
	if len(problems) > 0 {
		t.Fatal(problems)
	}
	ask := func(user string, after int64, times int) Step {
		return Step{After: after, Descriptors: map[string]string{"user": user, "shop": "1"}, Times: times}
	}
	got, err := Simulate(c, time.Unix(1e9, 0), []Step{ask("a", 0, 5), ask("b", 0, 2), {Descriptors: map[string]string{"x": "y"}}, ask("a", 2*3600*1000, 1)})
	// Refusals of one policy do not count on the other.
	if want := []Simulated{{3, 2, "user"}, {1, 1, "all"}, {0, 1, ""}, {1, 0, ""}}; err != nil || !slices.Equal(got, want) {
		t.Errorf("got %+v %v, want %+v", got, err, want)
	}
	for name, steps := range map[string][]Step{
		"back in time": {ask("a", 5, 1), ask("a", 4, 1)}, "too many": {ask("a", 0, MaxSimulated), ask("a", 0, 1)}, "beyond a year": {ask("a", 1<<62, 1)},
	} {
		if _, err := Simulate(c, time.Unix(1e9, 0), steps); !errors.Is(err, policy.ErrInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
}
