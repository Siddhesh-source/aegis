package control

import (
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Siddhesh-source/seki/internal/policy"
)

func api(t *testing.T, s *Store, entries ...string) func(token, method, path, body string) (int, map[string]any) {
	a := &API{Store: s, Log: slog.New(slog.DiscardHandler), Compile: func(p *policy.Set) (*policy.Compiled, []policy.Problem) {
		return policy.Compile(p, policy.Backend{}, []byte(strings.Repeat("x", 32)))
	}}
	a.SetOperators(operators(t, entries...))
	h := a.Handler()
	return func(token, method, path, body string) (int, map[string]any) {
		t.Helper()
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		if token != "" {
			r.Header.Set("Authorization", "Bearer "+token)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		text, _ := io.ReadAll(w.Body)
		var v map[string]any
		if err := json.Unmarshal(text, &v); err != nil {
			t.Fatalf("%s %s: %v %q", method, path, err, text)
		}
		return w.Code, v
	}
}

// Every role against every operation, in its own namespace and in another.
func TestRoles(t *testing.T) {
	_, as := database(t)
	call := api(t, as("seki_change"), entry("viewer", `"viewer"`, `"shop"`, ""), entry("editor", `"editor"`, `"shop"`, ""),
		entry("publisher", `"publisher"`, `"shop"`, ""), entry("auditor", `"auditor"`, `"shop"`, ""))
	changes := 0
	for _, op := range []struct {
		method, path, body string
		may                string // roles
		want               int    // for those
	}{
		{"POST", "/v1/policies:validate", `{"namespace":"NS","policies":[]}`, "editor", 200},
		{"POST", "/v1/policies:simulate", `{"policies":{"namespace":"NS","policies":[]},"requests":[{"descriptors":{"user":"a"}}]}`, "editor", 200},
		{"POST", "/v1/changes", `{"namespace":"NS","replaces":REV,"action":"save","reason":"r","policies":{"namespace":"NS","policies":[]}}`, "editor", 200},
		{"POST", "/v1/changes", `{"namespace":"NS","replaces":REV,"action":"activate","version":1,"reason":"r"}`, "publisher", 200},
		{"POST", "/v1/changes", `{"namespace":"NS","replaces":REV,"action":"rollback","version":1,"reason":"r"}`, "publisher", 200},
		{"POST", "/v1/changes", `{"namespace":"NS","replaces":REV,"action":"shadow","version":1,"reason":"r"}`, "publisher", 400},
		{"POST", "/v1/changes", `{"namespace":"NS","replaces":REV,"action":"canary","version":1,"reason":"r"}`, "publisher", 400},
		{"POST", "/v1/changes", `{"namespace":"NS","replaces":REV,"action":"withdraw","version":1,"reason":"r"}`, "publisher", 400},
		{"GET", "/v1/changes?namespace=NS", "", "auditor", 200},
		{"GET", "/v1/status?namespace=NS", "", "viewer editor publisher auditor", 200},
		{"GET", "/v1/versions/1?namespace=NS", "", "viewer editor publisher auditor", 200},
	} {
		for _, who := range []string{"viewer", "editor", "publisher", "auditor", "stranger", ""} {
			for _, namespace := range []string{"vault", "shop"} {
				fill := strings.NewReplacer("NS", namespace, "REV", fmt.Sprint(changes))
				want := http.StatusForbidden
				if who == "stranger" || who == "" {
					want = http.StatusUnauthorized
				} else if namespace == "shop" && strings.Contains(op.may, who) {
					want = op.want
				}
				got, v := call(who, op.method, fill.Replace(op.path), fill.Replace(op.body))
				if got != want {
					t.Errorf("%q %s %s %s in %s: got %d %v, want %d", who, op.method, op.path, op.body, namespace, got, v, want)
				}
				if got == 200 && op.path == "/v1/changes" {
					changes++
				}
			}
		}
	}
	_, v := call("auditor", "GET", "/v1/changes?namespace=shop", "")
	if log := v["changes"].([]any); len(log) != changes || log[0].(map[string]any)["actor"] != "publisher" || changes != 3 {
		t.Errorf("%d changes, and the log is %v", changes, log)
	}
}

func TestBadChanges(t *testing.T) {
	_, as := database(t)
	call := api(t, as("seki_change"), entry("ann", `"editor","publisher"`, `"*"`, ""))
	save := `{"namespace":"shop","replaces":0,"action":"save","reason":"r","policies":{"namespace":"shop","policies":[%s]}}`
	for name, c := range map[string]struct {
		body, code string
	}{
		"a policy that does not compile": {fmt.Sprintf(save, `{"id":"X"}`), "INVALID_REQUEST"},
		"a misspelt field":               {fmt.Sprintf(save, `{"limits":1}`), "INVALID_REQUEST"},
		"for another namespace":          {`{"namespace":"vault","replaces":0,"action":"save","reason":"r","policies":{"namespace":"shop","policies":[]}}`, "INVALID_REQUEST"},
		"no reason":                      {`{"namespace":"shop","replaces":0,"action":"save","policies":{"namespace":"shop","policies":[]}}`, "INVALID_REQUEST"},
		"an old revision":                {`{"namespace":"shop","replaces":7,"action":"activate","version":1,"reason":"r"}`, "CONFLICT"},
		"a version that is not there":    {`{"namespace":"shop","replaces":0,"action":"activate","version":1,"reason":"r"}`, "NOT_FOUND"},
	} {
		if _, v := call("ann", "POST", "/v1/changes", c.body); v["code"] != c.code {
			t.Errorf("%s: %v, want %s", name, v, c.code)
		}
	}
	if status, v := call("ann", "POST", "/v1/policies:validate", `{"namespace":"shop","policies":[{"id":"X"}]}`); status != 200 || v["valid"] != false || len(v["problems"].([]any)) == 0 {
		t.Errorf("validate: %d %v", status, v)
	}
}
