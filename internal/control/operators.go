package control

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"time"
)

// Role is what an operator may do. Everybody with a role may look.
type Role string

// The roles. Nobody gets one by having another.
const (
	Viewer    Role = "viewer"
	Editor    Role = "editor"    // writes versions, which change nothing yet
	Publisher Role = "publisher" // puts versions into force
	Auditor   Role = "auditor"   // reads who did what
)

// Operator is a person or a pipeline that manages policies. It has nothing to
// do with the clients that ask for decisions.
type Operator struct {
	Name       string   `json:"name"`
	Roles      []Role   `json:"roles"`
	Namespaces []string `json:"namespaces"` // "*" for all
	Tokens     []struct {
		SHA256  string    `json:"sha256"`
		Expires time.Time `json:"expires"`
	} `json:"tokens"`
}

// may reports whether an operator has one of these roles for a namespace. No
// role in the question means any.
func (o *Operator) may(namespace string, roles ...Role) bool {
	if !slices.Contains(o.Namespaces, "*") && !slices.Contains(o.Namespaces, namespace) {
		return false
	}
	return len(roles) == 0 || slices.ContainsFunc(roles, func(r Role) bool { return slices.Contains(o.Roles, r) })
}

// Operators finds an operator by its token. It never changes.
type Operators struct {
	tokens map[[sha256.Size]byte]key
}

type key struct {
	of      *Operator
	expires time.Time // zero for never
}

// ParseOperators reads the file of operators.
func ParseOperators(text []byte) (*Operators, error) {
	var file struct {
		Operators []*Operator `json:"operators"`
	}
	if err := strict(bytes.NewReader(text), &file); err != nil {
		return nil, fmt.Errorf("operators: %w", err)
	}
	all := &Operators{map[[sha256.Size]byte]key{}}
	seen := map[string]bool{}
	for i, o := range file.Operators {
		if o == nil || o.Name == "" || seen[o.Name] || len(o.Roles) == 0 || len(o.Namespaces) == 0 {
			return nil, fmt.Errorf("operators: number %d needs a name of its own, roles and namespaces", i+1)
		}
		seen[o.Name] = true
		for _, r := range o.Roles {
			if !slices.Contains([]Role{Viewer, Editor, Publisher, Auditor}, r) {
				return nil, fmt.Errorf("operators: %s has the unknown role %q", o.Name, r)
			}
		}
		for _, t := range o.Tokens {
			h, err := hex.DecodeString(t.SHA256)
			if err != nil || len(h) != sha256.Size {
				return nil, fmt.Errorf("operators: a token of %s is not a SHA-256 hash in hex", o.Name)
			}
			if _, ok := all.tokens[[sha256.Size]byte(h)]; ok {
				return nil, fmt.Errorf("operators: a token of %s is used twice", o.Name)
			}
			all.tokens[[sha256.Size]byte(h)] = key{o, t.Expires}
		}
	}
	return all, nil
}

func (o *Operators) find(token string, now time.Time) *Operator {
	k, ok := o.tokens[sha256.Sum256([]byte(token))]
	if !ok || !k.expires.IsZero() && !now.Before(k.expires) {
		return nil
	}
	return k.of
}

// strict reads one JSON value and nothing after it. Unknown fields are errors.
func strict(r *bytes.Reader, into any) error {
	d := json.NewDecoder(r)
	d.DisallowUnknownFields()
	if err := d.Decode(into); err != nil {
		return err
	}
	if _, err := d.Token(); !errors.Is(err, io.EOF) {
		return errors.New("text after the end")
	}
	return nil
}
