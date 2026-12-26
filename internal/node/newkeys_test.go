package node_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/Siddhesh-source/seki/internal/testenv"
)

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
