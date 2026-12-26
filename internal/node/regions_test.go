package node_test

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Siddhesh-source/seki/internal/storage"
	"github.com/Siddhesh-source/seki/internal/testenv"
)

// Two simulated regions, each with a node and a Redis of its own, share a
// window. Their coordinator fails over meanwhile. They go on with what they
// hold, and the window never gives more than its limit.
func TestRegionalPolicy(t *testing.T) {
	const most = 20_000
	pair := testenv.PostgresPair(t)
	if err := storage.InstallPostgres(t.Context(), pair.DSN()); err != nil {
		t.Fatal(err)
	}
	s := prepare(t, testenv.Redis(t).Addr)
	s.write("shop.json", []byte(`{"namespace":"shop","policies":[{"id":"all","match":{"tenant":"*"},
		"algorithm":{"type":"fixed_window","limit":20000,"calendar":"month","zone":"UTC"},
		"profile":"regional","accounting":"compensated","on_failure":{"mode":"closed"}}]}`))
	s.write("dsn", []byte(pair.DSN()))
	s.config["postgres"] = object{"dsn_file": "dsn", "pool": 8, "timeout": "1s"}
	token := s.one()
	askers := []*rpc{overGRPC(t, s.running(), nil)}
	s.config["redis"].(object)["addresses"] = []string{testenv.Redis(t).Addr}
	askers = append(askers, overGRPC(t, s.running(), nil))

	ctx, stop := context.WithTimeout(t.Context(), 40*time.Second)
	defer stop()
	var allowed, refused atomic.Int64
	var wg sync.WaitGroup
	for i := range 16 {
		wg.Go(func() {
			for ; ctx.Err() == nil; time.Sleep(2 * time.Millisecond) {
				d, err := askers[i%2].decide(t.Context(), token, question{Descriptors: map[string]string{"tenant": "wide"}})
				switch {
				case err != nil || d.Error != "":
					t.Errorf("got %+v %v", d, err)
				case d.Allowed:
					allowed.Add(1)
				case !d.Degraded:
					refused.Add(1)
				}
			}
		})
	}
	time.Sleep(500 * time.Millisecond)
	before := allowed.Load()
	pair.FailPostgres(t, true)
	during := allowed.Load() - before
	for refused.Load() < 1000 && ctx.Err() == nil {
		time.Sleep(50 * time.Millisecond)
	}
	stop()
	wg.Wait()
	t.Logf("%d of %d were let through, %d while the coordinator failed over", allowed.Load(), most, during)
	if n := allowed.Load(); n > most || n < most*3/4 {
		t.Errorf("%d of %d were let through", n, most)
	}
	if during < 100 {
		t.Errorf("only %d were let through while the coordinator failed over", during)
	}
}
