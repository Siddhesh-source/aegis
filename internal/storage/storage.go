// Package storage holds the backends that count. Each says what it can
// promise; package policy refuses what it cannot.
package storage

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/redis/go-redis/v9"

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

// Misconfigured reports whether waiting will not help: the server is there, and
// somebody has to change it or our configuration.
func Misconfigured(err error) bool {
	if errors.Is(err, ErrUnsafe) {
		return true
	}
	var r redis.Error
	if errors.As(err, &r) {
		return slices.ContainsFunc([]string{"NOAUTH", "WRONGPASS", "NOPERM"}, func(s string) bool { return strings.HasPrefix(r.Error(), s) })
	}
	var pg *pgconn.PgError
	// Wrong credentials, no such database or schema, no such function or right.
	return errors.As(err, &pg) && slices.Contains([]string{"28", "3D", "3F", "42"}, pg.Code[:min(2, len(pg.Code))])
}
