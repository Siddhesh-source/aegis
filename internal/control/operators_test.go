package control

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
	"testing"
	"time"
)

// entry is an operator whose token is its name.
func entry(name, roles, namespaces, expires string) string {
	h := sha256.Sum256([]byte(name))
	return fmt.Sprintf(`{"name":%q,"roles":[%s],"namespaces":[%s],"tokens":[{"sha256":%q%s}]}`, name, roles, namespaces, hex.EncodeToString(h[:]), expires)
}

func operators(t *testing.T, entries ...string) *Operators {
	t.Helper()
	o, err := ParseOperators([]byte(`{"operators":[` + strings.Join(entries, ",") + `]}`))
	if err != nil {
		t.Fatal(err)
	}
	return o
}

func TestOperators(t *testing.T) {
	all := operators(t, entry("ann", `"editor"`, `"shop"`, ""), entry("old", `"editor"`, `"*"`, `,"expires":"2020-01-01T00:00:00Z"`))
	if ann := all.find("ann", time.Now()); ann == nil || !ann.may("shop", Editor) || !ann.may("shop") || ann.may("shop", Publisher) || ann.may("vault") {
		t.Errorf("ann is %+v", ann)
	}
	for _, token := range []string{"old", "bob", ""} {
		if o := all.find(token, time.Now()); o != nil {
			t.Errorf("the token %q is good for %s", token, o.Name)
		}
	}
	for name, text := range map[string]string{
		"unknown role": `{"operators":[` + entry("ann", `"root"`, `"*"`, "") + `]}`,
		"no role":      `{"operators":[` + entry("ann", ``, `"*"`, "") + `]}`,
		"twice":        `{"operators":[` + entry("ann", `"editor"`, `"*"`, "") + `,` + entry("ann", `"viewer"`, `"*"`, "") + `]}`,
		"misspelt":     `{"operator":[]}`,
		"more text":    `{"operators":[]} }`,
		"no hash":      `{"operators":[{"name":"ann","roles":["editor"],"namespaces":["*"],"tokens":[{"sha256":"ann"}]}]}`,
	} {
		if _, err := ParseOperators([]byte(text)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}
