package bound

import (
	"math"
	"math/rand/v2"
	"testing"
)

func check(t *testing.T, a []Admission, b Bound) (Violation, bool) {
	t.Helper()
	v, found, err := Check(a, b)
	if err != nil {
		t.Fatal(err)
	}
	return v, found
}

// exact returns admissions that use up a rate completely, but no more.
func exact(burst, interval int64, more int) []Admission {
	a := []Admission{{At: 1000, Cost: burst}}
	for i := range more {
		a = append(a, Admission{At: 1000 + int64(i+1)*interval, Cost: 1})
	}
	return a
}

func TestRate(t *testing.T) {
	b := Rate{Burst: 100, Interval: 10}
	a := exact(100, 10, 1000)
	if v, found := check(t, a, b); found {
		t.Fatalf("exactly at the bound: %v", v)
	}
	// One request more, anywhere, is found.
	for _, at := range []int64{1000, 1001, 5555, 11000} {
		v, found := check(t, append(a[:len(a):len(a)], Admission{At: at, Cost: 1}), b)
		if !found || v.Admitted != v.Allowed+1 {
			t.Errorf("one too many at %d: %v, %v", at, v, found)
		}
	}
	// One microsecond early is too early.
	a[500].At--
	if _, found := check(t, a, b); !found {
		t.Error("an early admission was not found")
	}
}

// Times from the caller are a little wrong. That must not look like a
// violation, and must not hide one.
func TestRateWithSlack(t *testing.T) {
	b := Rate{Burst: 100, Interval: 10, Slack: 9}
	a := exact(100, 10, 1000)
	for i := range a {
		if i%2 == 1 {
			a[i].At -= 9
		}
	}
	if v, found := check(t, a, b); found {
		t.Errorf("times that are 9 off: %v", v)
	}
	if _, found := check(t, exact(101, 10, 1000), b); !found {
		t.Error("one request too many was not found")
	}
}

func TestRolling(t *testing.T) {
	b := Rolling{Limit: 3, Window: 100}
	full := []Admission{{0, 1}, {50, 2}, {100, 1}, {150, 2}}
	if v, found := check(t, full, b); found {
		t.Fatalf("exactly at the bound: %v", v)
	}
	if v, found := check(t, append(full, Admission{149, 1}), b); !found || v.Admitted != 4 {
		t.Errorf("one too many: %v, %v", v, found)
	}
}

func TestAligned(t *testing.T) {
	b := Aligned{Limit: 2, Window: 100, Offset: 30}
	// Four around an edge are fine for a fixed window. That is its weakness.
	edge := []Admission{{128, 1}, {129, 1}, {130, 1}, {131, 1}, {-171, 2}, {-170, 2}}
	if v, found := check(t, edge, b); found {
		t.Fatalf("exactly at the bound: %v", v)
	}
	if v, found := check(t, append(edge, Admission{229, 1}), b); !found || v.From != 130 || v.To != 229 {
		t.Errorf("one too many: %v, %v", v, found)
	}
	if _, found := check(t, edge, Rolling{Limit: 2, Window: 100}); !found {
		t.Error("a rolling bound accepts what only a fixed window allows")
	}
}

func TestOrderDoesNotMatter(t *testing.T) {
	if _, found := check(t, []Admission{{20, 1}, {0, 1}, {10, 1}}, Rate{Burst: 1, Interval: 10}); found {
		t.Error("sorted wrongly")
	}
}

func TestLargeNumbers(t *testing.T) {
	// The bound just fits into 64 bits. One more does not, and would look small.
	b := Rate{Burst: 1 << 19, Interval: 1<<45 - 1}
	if _, found := check(t, []Admission{{0, 1<<19 + 1}}, b); !found {
		t.Error("excess lost in an overflow")
	}
}

func TestWhatCannotBeJudged(t *testing.T) {
	for _, cost := range []int64{0, -1, math.MaxInt64} {
		if _, _, err := Check([]Admission{{0, 5}, {1, cost}}, Rolling{Limit: 10, Window: 10}); err == nil {
			t.Errorf("cost %d was accepted", cost)
		}
	}
}

// slow looks at every stretch. It follows the words of the bound, not the
// idea of the fast version.
func slow(a []Admission, allowed func(from, to int64) (int64, bool)) bool {
	for i := range a {
		for j := range a {
			limit, judged := allowed(a[i].At, a[j].At)
			if a[j].At < a[i].At || !judged {
				continue
			}
			var sum int64
			for _, x := range a {
				if x.At >= a[i].At && x.At <= a[j].At {
					sum += x.Cost
				}
			}
			if sum > limit {
				return true
			}
		}
	}
	return false
}

func TestAgainstEveryStretch(t *testing.T) {
	seed := rand.Uint64()
	t.Logf("seed %d", seed)
	r := rand.New(rand.NewPCG(seed, 0))
	var bad, good int
	for range 20_000 {
		a := make([]Admission, r.IntN(9))
		for i := range a {
			a[i] = Admission{At: r.Int64N(60) - 30, Cost: 1 + r.Int64N(3)}
		}
		limit, step := 1+r.Int64N(12), 1+r.Int64N(20)
		for name, c := range map[string]struct {
			b       Bound
			allowed func(from, to int64) (int64, bool)
		}{
			"rate":    {Rate{Burst: limit, Interval: step}, func(f, t int64) (int64, bool) { return limit + (t-f)/step, true }},
			"rolling": {Rolling{limit, step}, func(f, t int64) (int64, bool) { return limit, t-f < step }},
			"aligned": {Aligned{Limit: limit, Window: step, Offset: 7}, func(f, t int64) (int64, bool) {
				return limit, math.Floor(float64(f-7)/float64(step)) == math.Floor(float64(t-7)/float64(step))
			}},
		} {
			v, found := check(t, a, c.b)
			want := slow(a, c.allowed)
			if found != want {
				t.Fatalf("%s %+v on %v: found %v (%v), want %v", name, c.b, a, found, v, want)
			}
			if found && v.Admitted <= v.Allowed {
				t.Fatalf("%s: a violation that is none: %v", name, v)
			}
			if want {
				bad++
			} else {
				good++
			}
		}
	}
	if bad < 5000 || good < 5000 {
		t.Errorf("one-sided cases: %d with a violation, %d without", bad, good)
	}
}
