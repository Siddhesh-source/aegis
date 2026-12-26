package node_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/Siddhesh-source/seki/internal/control"
	"github.com/Siddhesh-source/seki/internal/testenv"
)

// Scenario A16, and the loss of the store: a shadow refuses nobody, a canary
// decides for its share, a rollback undoes it. Without the store everything
// goes on, also after a restart.
func TestPoliciesFromTheStore(t *testing.T) {
	db := testenv.Postgres(t)
	s := prepare(t, testenv.Redis(t).Addr)
	delete(s.config, "policies")
	s.config["control"] = object{"dsn_file": "control.dsn", "snapshots": "snapshots", "name": "one"}
	s.write("control.dsn", []byte(db.DSN()))
	token := s.one()
	if err := control.Install(t.Context(), db.DSN()); err != nil {
		t.Fatal(err)
	}
	store, err := control.Open(t.Context(), db.DSN())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(store.Close)
	var at int64
	apply := func(c control.Change, limit int) {
		t.Helper()
		c.Namespace, c.Actor, c.Reason = "shop", "ann", "test"
		c.Document = fmt.Sprintf(`{"namespace":"shop","policies":[{"id":"p","match":{"user":"*"},"algorithm":{"type":"fixed_window","limit":%d,"window":"24h"},
			"profile":"standard","accounting":"atomic","on_failure":{"mode":"closed"}}]}`, limit)
		now, err := store.Apply(t.Context(), at, c)
		if err != nil {
			t.Fatal(err)
		}
		at = now.Revision
	}

	n := s.start()
	over := overREST(t, n, nil)
	ask := func(user string) reply {
		t.Helper()
		d, err := over.decide(t.Context(), token, question{Descriptors: map[string]string{"user": user}})
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	reaches := func(version int64) {
		t.Helper()
		until(t, fmt.Sprint("version ", version), func() bool { return ask("probe").Version == version })
	}
	if d := ask("alice"); d.Error != "FORBIDDEN" {
		t.Errorf("before the first version: %+v", d)
	}
	apply(control.Change{Action: control.Save}, 1000)
	apply(control.Change{Action: control.Activate, Version: 1}, 0)
	reaches(1)

	apply(control.Change{Action: control.Save}, 1)
	apply(control.Change{Action: control.Shadow, Version: 2}, 0)
	until(t, "the shadow would refuse", func() bool {
		if d := ask("alice"); !d.Allowed || d.Version != 1 {
			t.Fatalf("beside a shadow: %+v", d)
		}
		_, metrics := get(t, "http://"+n.Admin+"/metrics")
		return strings.Contains(metrics, `seki_shadow_decisions_total{enforced="allowed",namespace="shop",shadow="refused"}`)
	})
	apply(control.Change{Action: control.Canary, Version: 2, State: control.State{By: "user", Share: 10_000}}, 0)
	reaches(2)
	if first, second := ask("bob"), ask("bob"); !first.Allowed || second.Allowed {
		t.Errorf("the canary decides %+v, then %+v", first, second)
	}
	apply(control.Change{Action: control.Rollback, Version: 1}, 0)
	reaches(3)
	if d := ask("bob"); !d.Allowed || d.Limit != 1000 {
		t.Errorf("after the rollback: %+v", d)
	}

	if want := fmt.Sprintf(`seki_policy_revision{namespace="shop"} %d`, at); !strings.Contains(metrics(t, n), want) {
		t.Errorf("the metrics do not say %s", want)
	}

	db.Cut(t)
	if d := ask("carol"); !d.Allowed || d.Version != 3 || d.Degraded {
		t.Errorf("without the store: %+v", d)
	}
	if err := n.Stop(); err != nil {
		t.Error(err)
	}
	n = s.running()
	over = overREST(t, n, nil)
	if d := ask("carol"); !d.Allowed || d.Version != 3 || d.Remaining != 998 {
		t.Errorf("restarted without the store: %+v", d)
	}
	db.Join(t)
	if store, err = control.Open(t.Context(), db.DSN()); err != nil { // the old connections were cut
		t.Fatal(err)
	}
	t.Cleanup(store.Close)
	apply(control.Change{Action: control.Save}, 5)
	apply(control.Change{Action: control.Activate, Version: 4}, 0)
	reaches(4)
}
