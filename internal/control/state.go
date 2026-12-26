// Package control keeps the policies: versions that never change, who may put
// them into force, and a log of everybody who did. Nodes follow it and never
// need it for a decision.
//
// docs/DESIGN.md §10 has the rules.
package control

import (
	"errors"
	"fmt"
	"time"
)

// Errors of a change.
var (
	// ErrConflict means that somebody else was faster. Look again, then decide.
	ErrConflict = errors.New("the namespace has changed since")
	ErrInvalid  = errors.New("invalid change")
	ErrNotFound = errors.New("no such version")
)

// State is what a namespace runs since a revision.
type State struct {
	Namespace string `json:"namespace"`
	Revision  int64  `json:"revision"` // counts the changes
	Latest    int64  `json:"latest"`   // the newest version
	Active    int64  `json:"active"`   // 0 for none
	Trial     int64  `json:"trial,omitempty"`
	Shadow    bool   `json:"shadow,omitempty"`
	By        string `json:"by,omitempty"`    // the descriptor that a canary goes by
	Share     int    `json:"share,omitempty"` // of 10,000 values
}

// Actions that change a namespace.
const (
	Save     = "save"
	Shadow   = "shadow"
	Canary   = "canary"
	Activate = "activate"
	Withdraw = "withdraw" // the trial
	Rollback = "rollback" // a new version with the content of an old one
)

// Change is one step, and a line of the audit log.
type Change struct {
	Action  string    `json:"action"`
	Version int64     `json:"version"`
	Actor   string    `json:"actor"`
	Reason  string    `json:"reason"`
	At      time.Time `json:"at"`
	State             // since then

	Document string `json:"-"` // to save
}

// next checks a change and says what the namespace runs after it.
func (s State) next(c *Change) (State, error) {
	if c.Actor == "" || c.Reason == "" || len(c.Reason) > 1000 {
		return s, fmt.Errorf("%w: it needs a reason of at most 1000 bytes", ErrInvalid)
	}
	n := s
	n.Revision++
	trial := func(shadow bool, by string, share int) {
		n.Trial, n.Shadow, n.By, n.Share = c.Version, shadow, by, share
	}
	switch c.Action {
	case Save:
		n.Latest++
		c.Version = n.Latest
		return n, nil
	case Rollback:
		n.Latest++
		n.Active = n.Latest
	case Withdraw:
		if c.Version != s.Trial || s.Trial == 0 {
			return s, fmt.Errorf("%w: version %d is no trial", ErrInvalid, c.Version)
		}
	case Shadow, Canary, Activate:
		if c.Version <= s.Active {
			return s, fmt.Errorf("%w: version %d is not newer than the active one; to go back, roll back", ErrInvalid, c.Version)
		}
		if c.Action != Activate && s.Active == 0 {
			return s, fmt.Errorf("%w: a trial needs an active version beside it", ErrInvalid)
		}
	default:
		return s, fmt.Errorf("%w: unknown action %q", ErrInvalid, c.Action)
	}
	if c.Version < 1 || c.Version > s.Latest {
		return s, ErrNotFound
	}
	switch c.Action {
	case Shadow:
		trial(true, "", 0)
	case Canary:
		if c.By == "" || c.Share < 1 || c.Share > 10_000 {
			return s, fmt.Errorf("%w: a canary needs a descriptor and a share from 1 to 10,000", ErrInvalid)
		}
		trial(false, c.By, c.Share)
	default:
		if c.Action == Activate {
			n.Active = c.Version
		}
		n.Trial, n.Shadow, n.By, n.Share = 0, false, "", 0
	}
	return n, nil
}
