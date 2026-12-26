package node_test

import (
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Siddhesh-source/seki/internal/testenv"
)

// A node starts while Redis is away, decides by failure mode, and uses Redis as
// soon as it is there. A Redis that may forget limits is never used.
func TestStartWithoutRedis(t *testing.T) {
	b := testenv.Redis(t)
	b.Cut(t)
	s := prepare(t, b.Addr)
	token := s.one()
	n := s.running()
	over := overREST(t, n, nil)
	q := question{Descriptors: map[string]string{"tenant": "large"}}
	if d, err := over.decide(t.Context(), token, q); err != nil || !d.Degraded || d.Allowed {
		t.Errorf("without Redis: got %+v %v", d, err)
	}
	if status, _ := get(t, "http://"+n.Admin+"/readyz"); status != 204 {
		t.Errorf("not ready: %d", status)
	}
	b.Config(t, "maxmemory-policy", "allkeys-lru")
	b.Join(t)
	time.Sleep(3 * time.Second) // two checks
	if d, err := over.decide(t.Context(), token, q); err != nil || !d.Degraded {
		t.Errorf("a Redis that evicts is used: %+v %v", d, err)
	}
	b.Config(t, "maxmemory-policy", "noeviction")
	until(t, "Redis is used", func() bool {
		d, err := over.decide(t.Context(), token, q)
		return err == nil && !d.Degraded && d.Allowed
	})
}

// Scenario A05: Redis is gone, frozen, slow or cut off while requests come in.
// Every answer comes in time and follows the failure mode of its policy.
func TestOutageUnderLoad(t *testing.T) {
	b := testenv.Redis(t)
	s := prepare(t, b.Addr)
	policies := make([]string, 0, 3)
	for id, mode := range map[string]string{"open": `{"mode":"open"}`, "closed": `{"mode":"closed"}`, "local": `{"mode":"local","share":0.5}`} {
		policies = append(policies, fmt.Sprintf(`{"id":%q,"match":{%q:"*"},"algorithm":{"type":"gcra","limit":40,"window":"24h","burst":40},
			"profile":"standard","accounting":"atomic","on_failure":%s}`, id, id, mode))
	}
	s.write("shop.json", []byte(`{"namespace":"shop","policies":[`+strings.Join(policies, ",")+`]}`))
	const timeout, most = 100 * time.Millisecond, 400 * time.Millisecond // of a test machine with other work
	s.config["redis"].(object)["timeout"] = timeout.String()
	token := s.one()
	n := s.running()
	over := []asker{overREST(t, n, nil), overGRPC(t, n, nil)}

	for name, f := range map[string]struct{ start, end func() }{
		"cut off": {func() { b.Cut(t) }, func() { b.Join(t) }},
		"frozen":  {func() { b.Freeze(t) }, func() { b.Thaw(t) }},
		"slow":    {func() { b.Slow(t, time.Second) }, func() { b.Slow(t, 0) }},
		"killed":  {func() { b.Kill(t) }, func() { b.Start(t) }},
	} {
		t.Run(name, func(t *testing.T) {
			f.start()
			var mu sync.Mutex
			allowed := map[string]int{}
			var wg sync.WaitGroup
			for w := range 30 {
				mode := []string{"open", "closed", "local"}[w%3]
				wg.Go(func() {
					for range 20 {
						start := time.Now()
						d, err := over[w/3%2].decide(t.Context(), token, question{Descriptors: map[string]string{mode: name}})
						if took := time.Since(start); took > most {
							t.Errorf("%s: answered after %v", mode, took)
						}
						if err != nil || d.Error != "" || !d.Degraded || d.Reason != "BACKEND_UNAVAILABLE" || d.Policy != mode {
							t.Errorf("%s: got %+v %v", mode, d, err)
							return
						}
						if d.Allowed {
							mu.Lock()
							allowed[mode]++
							mu.Unlock()
						}
					}
				})
			}
			wg.Wait()
			if allowed["open"] != 200 || allowed["closed"] != 0 || allowed["local"] != 20 {
				t.Errorf("allowed %v of 200 each, want all, none and 20", allowed)
			}
			until(t, "the metrics show the outage", func() bool { // it has to last for a moment
				if d, err := over[0].decide(t.Context(), token, question{Descriptors: map[string]string{"closed": name}}); err != nil || !d.Degraded {
					t.Errorf("got %+v %v", d, err)
				}
				m := metrics(t, n)
				return strings.Contains(m, `seki_backend_away{backend="redis"} 1`) && strings.Contains(m, `degraded="true"`)
			})
			if status, _ := get(t, "http://"+n.Admin+"/readyz"); status != 204 {
				t.Errorf("not ready (%d): all nodes would leave the load balancer together", status)
			}
			f.end()
			end := time.Now()
			for {
				d, err := over[0].decide(t.Context(), token, question{Descriptors: map[string]string{"closed": name + " later"}})
				if err != nil {
					t.Fatal(err)
				}
				if d.Allowed && !d.Degraded {
					break
				}
				if time.Since(end) > 10*time.Second {
					t.Fatalf("still degraded 10 s after the end: %+v", d)
				}
				time.Sleep(20 * time.Millisecond)
			}
		})
	}
}
