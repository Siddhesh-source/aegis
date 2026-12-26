package main

import (
	"bytes"
	"log/slog"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"crypto/sha256"
	"encoding/hex"

	"github.com/Siddhesh-source/seki/internal/control"
	"github.com/Siddhesh-source/seki/internal/policy"
	"github.com/Siddhesh-source/seki/internal/testenv"
)

// A day in the life of a limit, as an operator types it.
func TestCommands(t *testing.T) {
	db := testenv.Postgres(t)
	if err := control.Install(t.Context(), db.DSN()); err != nil {
		t.Fatal(err)
	}
	store, err := control.Open(t.Context(), db.DSN())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(store.Close)
	api := &control.API{Store: store, Log: slog.New(slog.DiscardHandler), Compile: func(s *policy.Set) (*policy.Compiled, []policy.Problem) {
		return policy.Compile(s, policy.Backend{Profiles: []policy.Profile{policy.Standard}}, []byte(strings.Repeat("x", 32)))
	}}
	hash := sha256.Sum256([]byte("secret"))
	operators, err := control.ParseOperators([]byte(`{"operators":[{"name":"ann","roles":["editor","publisher","auditor"],"namespaces":["shop"],"tokens":[{"sha256":"` + hex.EncodeToString(hash[:]) + `"}]}]}`))
	if err != nil {
		t.Fatal(err)
	}
	api.SetOperators(operators)
	server := httptest.NewServer(api.Handler())
	t.Cleanup(server.Close)

	file := filepath.Join(t.TempDir(), "shop.json")
	limit := func(n string) {
		text := `{"namespace":"shop","policies":[{"id":"login","match":{"user":"*"},"algorithm":{"type":"gcra","limit":` + n + `,"window":"1m","burst":5},
			"profile":"standard","accounting":"atomic","on_failure":{"mode":"open"}}]}`
		if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	requests := filepath.Join(t.TempDir(), "requests.json")
	if err := os.WriteFile(requests, []byte(`[{"descriptors":{"user":"alice"},"times":9}]`), 0o600); err != nil {
		t.Fatal(err)
	}
	limit("5")
	for _, step := range []struct{ command, want, fails string }{
		{"validate FILE", "shop: 1 policies are valid", ""},
		{"simulate FILE REQUESTS", "1     5        4        login", ""},
		{"plan FILE", "+ {\"id\":\"login\"", ""},
		{"apply FILE", "", "INVALID_REQUEST: invalid change: it needs a reason"},
		{"-reason start apply FILE", "revision 2, active version 1\n", ""},
		{"plan FILE", "no difference from version 1", ""},
		{"LIMIT 9", "", ""},
		{"plan FILE", "different from version 1", ""},
		{"-reason try -shadow apply FILE", "version 2 as a shadow", ""},
		{"-reason try -namespace shop -by user -share 2.5 canary", "version 2 for 2.5% by user", ""},
		{"-reason more -namespace shop -share 50 canary", "version 2 for 50% by user", ""},
		{"-reason good -namespace shop activate", "active version 2\n", ""},
		{"-reason bad -namespace shop -version 1 rollback", "active version 3\n", ""},
		{"-reason none -namespace shop withdraw", "", "version 0 is no trial"},
		{"-namespace shop status", "active 3", ""},
		{"-namespace shop audit", `"more"`, ""},
		{"-namespace vault status", "", "FORBIDDEN"},
		{"LIMIT 0", "", ""},
		{"validate FILE", "login: ", "not valid"},
		{"status", "", "needs -namespace"},
		{"explode", "", "needs a command"},
	} {
		if n, ok := strings.CutPrefix(step.command, "LIMIT "); ok {
			limit(n)
			continue
		}
		var out bytes.Buffer
		args := append([]string{"-server", server.URL}, strings.Fields(strings.NewReplacer("FILE", file, "REQUESTS", requests).Replace(step.command))...)
		err := run(t.Context(), args, "secret", &out)
		if !strings.Contains(out.String(), step.want) || (err == nil) != (step.fails == "") || err != nil && !strings.Contains(err.Error(), step.fails) {
			t.Errorf("%s: %q %v, want %q %q", step.command, out.String(), err, step.want, step.fails)
		}
	}
}
