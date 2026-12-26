package node_test

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Siddhesh-source/seki/internal/testenv"
)

// Scenario A14: two nodes, one limit, and a tenant that asks for far more than
// it may. The other tenant does not notice, and the limit holds.
func TestFairPolicy(t *testing.T) {
	s := prepare(t, testenv.Redis(t).Addr)
	s.write("shop.json", []byte(`{"namespace":"shop","policies":[{"id":"api","match":{"tenant":"*"},
		"algorithm":{"type":"token_bucket","limit":200,"window":"1s","burst":200},"profile":"standard","accounting":"atomic","on_failure":{"mode":"closed"},
		"shares":{"by":"tenant","members":{"gold":{"weight":3}}}}]}`))
	token := s.one()
	nodes := []*rpc{overGRPC(t, s.running(), nil), overGRPC(t, s.running(), nil)}
	var noisy, all atomic.Int64
	ask := func(i int, q question) bool {
		d, err := nodes[i%2].decide(t.Context(), token, q)
		if err != nil || d.Error != "" || !d.Allowed && d.Retry < 1 {
			t.Errorf("got %+v %v", d, err)
		}
		if d.Allowed {
			all.Add(1)
		}
		return d.Allowed
	}
	start := time.Now()
	end := start.Add(5 * time.Second)
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Go(func() {
			for ; time.Now().Before(end); time.Sleep(2 * time.Millisecond) {
				if ask(i, question{Descriptors: map[string]string{"tenant": "noisy"}}) {
					noisy.Add(1)
				}
			}
		})
	}
	time.Sleep(2100 * time.Millisecond) // it is known after one round
	asked, got := 0, 0
	for ; time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		asked++
		if ask(asked, question{Descriptors: map[string]string{"tenant": "quiet"}}) {
			got++
		}
	}
	wg.Wait()
	if waited := 65; got < asked-waited || got < 50 { // at most one round, and what one more request asks for
		t.Errorf("%d of %d requests of the quiet tenant got through", got, asked)
	}
	if n, may := float64(all.Load()), 200*(1+time.Since(start).Seconds()); n > may || float64(noisy.Load()) < 400 {
		t.Errorf("%.0f got through and %d were noisy, but the limit is %.0f", n, noisy.Load(), may)
	}

	time.Sleep(2100 * time.Millisecond) // the round after a flood still belongs to it
	again := question{ID: "same", Descriptors: map[string]string{"tenant": "gold"}}
	for range 3 {
		if !ask(0, again) {
			t.Error("a repetition got another answer")
		}
	}
}
