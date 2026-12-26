package lease

import (
	"context"
	"errors"
	"math/rand/v2"
	"strconv"
	"strings"
	"time"

	"github.com/Siddhesh-source/seki/internal/algorithm"
)

// Decide implements storage.Backend. A caller that may repeat its request is
// counted at the coordinator, which remembers it for all regions.
func (l regional) Decide(ctx context.Context, r algorithm.Request) (algorithm.Answer, error) {
	if len(r.Counts) != 1 || r.Record != "" && !r.Own {
		return l.Backend.Decide(ctx, r)
	}
	c := r.Counts[0]
	for range 3 {
		s, err := l.spend(ctx, c, r.Cost)
		if err != nil {
			return algorithm.Answer{}, err
		}
		if s.enough {
			if s.ask {
				l.ask(ctx, r, s.now, s.rate)
			}
			return algorithm.Answer{Allowed: true, Budget: s.paid,
				Limits: []algorithm.Decision{{Allowed: true, Remaining: s.left, Reset: max(1, s.reset), At: s.now}}}, nil
		}
		if no, known := l.region.short(c); known {
			// Nobody waits for a coordinator that had hardly anything a moment ago.
			if !time.Now().Before(no.until) {
				l.ask(ctx, r, s.now, max(s.rate, r.Demand*r.Cost))
			}
			return refusal(s, max(time.Until(no.until), no.retry, tight)), nil
		}
		q := l.ask(ctx, r, s.now, max(s.rate, r.Demand*r.Cost))
		select {
		case <-ctx.Done():
			return algorithm.Answer{}, ctx.Err()
		case <-q.done:
		}
		if q.err != nil || q.cost > 0 && r.Cost >= q.cost {
			return q.answer, q.err
		}
	}
	return refusal(spent{now: time.Now().UnixMicro()}, tight), nil // others were faster each time
}

func refusal(s spent, wait time.Duration) algorithm.Answer {
	retry := wait.Microseconds()
	return algorithm.Answer{Limits: []algorithm.Decision{{Remaining: s.left, Retry: retry, Reset: max(retry, s.reset), At: s.now}}}
}

// short returns what is known about a limit that is nearly used up.
func (r *Region) short(c algorithm.Count) (scarce, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	s, ok := r.scarce[c]
	if ok && !time.Now().Before(s.ends) {
		delete(r.scarce, c)
		return s, false
	}
	return s, ok
}

// ask gets a budget for a region that needs so much in a second. One node asks
// once at a time for a limit.
func (l regional) ask(ctx context.Context, r algorithm.Request, now, rate int64) *question {
	g, c := l.region, r.Counts[0]
	g.mu.Lock()
	defer g.mu.Unlock()
	if q := g.asking[c]; q != nil {
		return q
	}
	q := &question{done: make(chan struct{})}
	g.asking[c] = q
	want := max(r.Cost, min(int64(float64(rate)*g.last.Seconds()), c.Limit.Capacity()/2))
	if s, ok := g.scarce[c]; ok {
		want = max(r.Cost, min(want, 2*s.size))
	}
	go func() { // others wait for this too, so it does not end with its caller
		size := l.grant(context.WithoutCancel(ctx), r, now, want, q)
		g.mu.Lock()
		defer g.mu.Unlock()
		delete(g.asking, c)
		if q.err == nil && size < want && (len(g.scarce) < most) {
			at := time.Now()
			s := scarce{size: size, until: at.Add(tight), ends: at.Add(time.Second)}
			if size == 0 {
				s.retry = time.Duration(q.answer.Limits[0].Retry) * time.Microsecond
				s.until = at.Add(max(tight, min(s.retry, time.Second)))
			}
			g.scarce[c] = s
		} else {
			delete(g.scarce, c)
		}
		close(q.done)
	}()
	return q
}

// grant asks the coordinator for as much as there is, and puts it into the
// region. It returns how much that was.
func (l regional) grant(ctx context.Context, r algorithm.Request, now, want int64, q *question) int64 {
	c := r.Counts[0]
	for try := range 3 {
		number := rand.Uint64N(1<<53-1) + 1 // exact in Lua too
		g := l.request(c, want, number)
		a, err := l.Backend.Decide(ctx, g)
		if err != nil {
			q.err = err
			return 0
		}
		if a.Allowed {
			d := a.Limits[0]
			last := l.region.last
			if c.Limit.Kind == algorithm.FixedWindow { // what is left ends with its window
				last = min(last, time.Duration(d.Reset)*time.Microsecond)
			}
			last -= last/500 + time.Millisecond // for clocks that do not run alike
			put, err := l.run(ctx, key(c), "put", number, want, now, last.Microseconds(), d.Reset, d.At)
			if err == nil && put[0] == "1" {
				time.AfterFunc(last+10*time.Millisecond, func() { _, _ = l.spend(ctx, c, 0) }) // returns what is left
				return want
			}
			if err == nil { // too late to spend it
				l.giveRest(ctx, c, number, want, d.At)
				err = errors.New("the coordinator took longer than a budget lasts")
			}
			q.err = err // if Redis has it after all, the region can spend it
			return 0
		}
		q.answer = a
		if q.cost = want; want == r.Cost {
			return 0
		}
		if half := a.Limits[0].Remaining / 2; try == 0 && half < want {
			want = max(r.Cost, half)
		} else {
			want = r.Cost
		}
	}
	return 0
}

// request is the grant with this number.
func (l regional) request(c algorithm.Count, cost int64, number uint64) algorithm.Request {
	partition := c.Key[:strings.Index(c.Key, "}")+1]
	return algorithm.Request{Counts: []algorithm.Count{c}, Cost: cost, Asks: "region", Own: true,
		Record: partition + ":r:" + strconv.FormatUint(number, 10)}
}

// giveRest returns what is left of a grant that nobody can spend any more. The
// coordinator takes it once, however often it is told.
func (l regional) giveRest(ctx context.Context, c algorithm.Count, number uint64, left, at int64) {
	done, err := l.Backend.GiveBack(ctx, l.request(c, left, number), algorithm.Answer{Allowed: true, Limits: []algorithm.Decision{{Allowed: true, At: at}}})
	if err != nil { // the region is cut off: later
		if _, err = l.run(ctx, key(c), "keep", number, left, 0, l.region.last.Microseconds(), 0, at); err == nil {
			time.AfterFunc(l.region.last+10*time.Millisecond, func() { _, _ = l.spend(ctx, c, 0) })
			return
		}
	}
	if !done {
		l.region.mu.Lock()
		defer l.region.mu.Unlock()
		l.region.wasted += left
	}
}

// GiveBack implements storage.Backend.
func (l regional) GiveBack(ctx context.Context, r algorithm.Request, a algorithm.Answer) (bool, error) {
	if a.Budget == 0 {
		return l.Backend.GiveBack(ctx, r, a)
	}
	v, err := l.run(ctx, key(r.Counts[0]), "refund", a.Budget, r.Cost)
	return err == nil && v[0] == "1", err
}
