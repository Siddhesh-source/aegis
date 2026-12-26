// Package storage holds the backends that count. Each says what it can
// promise; package policy refuses what it cannot.
package storage

import (
	"context"
	"errors"

	"github.com/Siddhesh-source/seki/internal/algorithm"
	"github.com/Siddhesh-source/seki/internal/policy"
)

// Backend decides in one atomic step.
type Backend interface {
	// Decide counts on all limits of the request, or on none. After an error
	// other than ErrInvalid or ErrConflict it may have counted.
	Decide(ctx context.Context, r algorithm.Request) (algorithm.Answer, error)

	// GiveBack takes back a counted answer, at most once.
	GiveBack(ctx context.Context, r algorithm.Request, a algorithm.Answer) (bool, error)

	// Profile is the guarantee that this backend offers.
	Profile() policy.Profile

	// OnePartition is true if one request can only use keys of one partition.
	OnePartition() bool

	// Check asks the server whether it is there and set up safely. A node calls
	// it before it trusts the backend.
	Check(ctx context.Context) error

	Close() error
}

// ErrUnsafe means that a backend is set up in a way that breaks a guarantee.
var ErrUnsafe = errors.New("unsafe backend")
