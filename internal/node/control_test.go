package node_test

import (
	"bytes"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/Siddhesh-source/seki/internal/control"
	"github.com/Siddhesh-source/seki/internal/testenv"
)

// An operator manages policies as api/control.yaml says. Credentials of
// clients are of no use there, and the other way round.
func TestControlAPI(t *testing.T) {
	db := testenv.Postgres(t)
	if err := control.Install(t.Context(), db.DSN()); err != nil {
		t.Fatal(err)
	}
	s := prepare(t, testenv.Redis(t).Addr)
	delete(s.config, "policies")
	s.config["control"] = object{"dsn_file": "control.dsn", "snapshots": "snapshots", "listen": "127.0.0.1:0", "operators": "operators.json"}
	s.write("control.dsn", []byte(db.DSN()))
	entry, operator := client("ann", "shop")
	entry["roles"] = []string{"editor", "publisher", "auditor"}
	s.json("operators.json", object{"operators": []object{entry}})
	token := s.one()
	n := s.running()

	check := follows(t, "control.yaml")
	call := func(token, method, path, body string, want int) string {
		t.Helper()
		r, err := http.NewRequestWithContext(t.Context(), method, "http://"+n.Control+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		r.Header.Set("Authorization", "Bearer "+token)
		r.Header.Set("Content-Type", "application/json")
		w, err := http.DefaultClient.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		defer w.Body.Close()
		answer, err := io.ReadAll(w.Body)
		if err != nil || w.StatusCode != want {
			t.Errorf("%s %s: got %d %s %v, want %d", method, path, w.StatusCode, answer, err, want)
		}
		check(r, []byte(body), w.StatusCode, w.Header, answer)
		return string(bytes.TrimSpace(answer))
	}
	policies := `{"namespace":"shop","policies":[{"id":"p","match":{"user":"*"},"algorithm":{"type":"gcra","limit":5,"window":"1h","burst":5},
		"profile":"standard","accounting":"atomic","on_failure":{"mode":"open"}}]}`
	call(token, "GET", "/v1/status?namespace=shop", "", 401)
	call(operator, "GET", "/v1/status?namespace=vault", "", 403)
	call(operator, "GET", "/v1/versions/1?namespace=shop", "", 404)
	call(operator, "POST", "/v1/policies:validate", policies, 200)
	call(operator, "POST", "/v1/policies:validate", strings.Replace(policies, "standard", "strict", 1), 200) // no backend for it
	call(operator, "POST", "/v1/policies:simulate", `{"policies":`+policies+`,"requests":[{"descriptors":{"user":"alice"},"times":9},{"after_ms":720000,"descriptors":{"user":"alice"}}]}`, 200)
	save := `{"namespace":"shop","replaces":0,"action":"save","reason":"start","policies":` + policies + `}`
	call(operator, "POST", "/v1/changes", save, 200)
	call(operator, "POST", "/v1/changes", save, 409)
	call(operator, "POST", "/v1/changes", `{"namespace":"shop","replaces":1,"action":"activate","version":1,"reason":"start"}`, 200)
	call(operator, "GET", "/v1/versions/1?namespace=shop", "", 200)
	call(operator, "GET", "/v1/changes?namespace=shop&before=2", "", 200)
	until(t, "the node says that it is there", func() bool {
		return strings.Contains(call(operator, "GET", "/v1/status?namespace=shop", "", 200), `,"revision":2,"at"`)
	})
	over := overREST(t, n, nil)
	if d, err := over.decide(t.Context(), token, question{Descriptors: map[string]string{"user": "alice"}}); err != nil || !d.Allowed || d.Version != 1 {
		t.Errorf("got %+v %v", d, err)
	}
	if d, err := over.decide(t.Context(), operator, question{}); err != nil || d.Error != "UNAUTHENTICATED" {
		t.Errorf("an operator may ask for decisions: %+v %v", d, err)
	}
}
