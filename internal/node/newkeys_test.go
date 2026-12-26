package node_test

import (
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Siddhesh-source/seki/internal/testenv"
)

// A namespace that fills its share of a node leaves the rest to others.
func TestShareOfANode(t *testing.T) {
	b := testenv.Redis(t)
	s := prepare(t, b.Addr)
	s.config["max_in_flight"], s.config["namespace_share"] = 10, 0.5
	entry, token := client("both", "shop", "vault")
	s.json("clients.json", object{"clients": []object{entry}})
	n := s.running()
	over := overREST(t, n, nil)
	loud := question{Namespace: "shop", Descriptors: map[string]string{"tenant": "large"}}
	if _, err := over.decide(t.Context(), token, loud); err != nil { // connects
		t.Fatal(err)
	}
	b.Slow(t, 300*time.Millisecond)
	defer b.Slow(t, 0)
	var wg sync.WaitGroup
	for range 5 {
		wg.Go(func() { _, _ = over.decide(t.Context(), token, loud) })
	}
	until(t, "the share is full", func() bool { return strings.Contains(metrics(t, n), "seki_running_decisions 5") })
	if d, err := over.decide(t.Context(), token, loud); err != nil || d.Error != "OVERLOADED" {
		t.Errorf("over its share: got %+v %v", d, err)
	}
	quiet := question{Namespace: "vault", Descriptors: map[string]string{"tenant": "a"}}
	if all, _, err := over.batch(t.Context(), token, []question{loud, quiet}); err != nil || all[0].Error != "OVERLOADED" || all[1].Error != "" {
		t.Errorf("a batch for both: got %+v %v", all, err)
	}
	wg.Wait()
}

// A namespace that started too many limits gets no new ones. Its known callers
// and other namespaces notice nothing.
func TestBudgetOfNewKeys(t *testing.T) {
	s := prepare(t, testenv.Redis(t).Addr)
	const policies = `"policies":[{"id":"user","match":{"user":"*"},"algorithm":{"type":"gcra","limit":100,"window":"1h","burst":100},
		"profile":"standard","accounting":"atomic","on_failure":{"mode":"open"}}]}`
	s.write("shop.json", []byte(`{"namespace":"shop","new_keys":{"limit":5,"window":"24h"},`+policies))
	s.write("vault.json", []byte(`{"namespace":"vault",`+policies))
	entry, token := client("both", "shop", "vault")
	s.json("clients.json", object{"clients": []object{entry}})
	n := s.running()
	over := []asker{overREST(t, n, nil), overGRPC(t, n, nil)}
	ask := func(i int, namespace string) reply {
		t.Helper()
		d, err := over[i%2].decide(t.Context(), token, question{Namespace: namespace, Descriptors: map[string]string{"user": fmt.Sprint("u", i)}})
		if err != nil || d.Error != "" || d.Degraded {
			t.Fatalf("got %+v %v", d, err)
		}
		return d
	}
	for i := range 20 {
		if d := ask(i, "shop"); d.Allowed != (i < 5) || i >= 5 && (d.Reason != "CARDINALITY_LIMIT" || d.Policy != "user" || d.Retry == 0) {
			t.Errorf("new caller %d: got %+v", i, d)
		}
	}
	for i := range 20 {
		if i < 5 && !ask(i, "shop").Allowed {
			t.Errorf("known caller %d is refused", i)
		}
		if !ask(i, "vault").Allowed {
			t.Errorf("caller %d of the other namespace is refused", i)
		}
	}
	if m := metrics(t, n); !strings.Contains(m, `seki_new_keys_total{namespace="shop"} 5`) || !strings.Contains(m, `seki_backend_away{backend="redis"} 0`) {
		t.Error("the metrics show something else")
	}
}
