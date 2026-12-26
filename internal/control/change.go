package control

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

const columns = "action, version, actor, reason, at, namespace, revision, latest, active, trial, shadow, by, share"

func (c *Change) fields() []any {
	return []any{&c.Action, &c.Version, &c.Actor, &c.Reason, &c.At, &c.Namespace, &c.Revision, &c.Latest, &c.Active, &c.Trial, &c.Shadow, &c.By, &c.Share}
}

// Apply makes one change, if the namespace is still at the revision that the
// change was made for. Of two people who change the same one, the second gets
// ErrConflict.
func (s *Store) Apply(ctx context.Context, replaces int64, c Change) (State, error) {
	now, err := s.State(ctx, c.Namespace)
	if err != nil {
		return now, err
	}
	if now.Revision != replaces {
		return now, fmt.Errorf("%w revision %d: it is at %d", ErrConflict, replaces, now.Revision)
	}
	next, err := now.next(&c)
	if err != nil {
		return now, err
	}
	if c.Action == Rollback {
		if c.Document, err = s.Document(ctx, c.Namespace, c.Version); err != nil {
			return now, err
		}
	}
	var document *string
	var sum []byte
	if c.Action == Save || c.Action == Rollback {
		h := sha256.Sum256([]byte(c.Document))
		document, sum = &c.Document, h[:]
	}
	// The primary key lets one writer in for each revision.
	_, err = s.pool.Exec(ctx, `WITH told AS (SELECT pg_notify('seki_control', $1))
		INSERT INTO seki_control.change (namespace, revision, action, version, actor, reason, latest, active, trial, shadow, by, share, document, sha256)
		SELECT $1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14 FROM told`,
		c.Namespace, next.Revision, c.Action, c.Version, c.Actor, c.Reason, next.Latest, next.Active, next.Trial, next.Shadow, next.By, next.Share, document, sum)
	var pg *pgconn.PgError
	if errors.As(err, &pg) && pg.Code == "23505" { // unique_violation
		return now, fmt.Errorf("%w revision %d", ErrConflict, replaces)
	}
	if err != nil {
		return now, err
	}
	return next, nil
}

// State is what a namespace runs now. One without changes is at revision 0.
func (s *Store) State(ctx context.Context, namespace string) (State, error) {
	c := Change{State: State{Namespace: namespace}}
	err := s.pool.QueryRow(ctx, "SELECT "+columns+" FROM seki_control.change WHERE namespace = $1 ORDER BY revision DESC LIMIT 1", namespace).Scan(c.fields()...)
	if errors.Is(err, pgx.ErrNoRows) {
		err = nil
	}
	return c.State, err
}

// Document returns the content of a version, if it is still what was saved.
func (s *Store) Document(ctx context.Context, namespace string, version int64) (string, error) {
	var text string
	var sum []byte
	err := s.pool.QueryRow(ctx, "SELECT document, sha256 FROM seki_control.change WHERE namespace = $1 AND latest = $2 AND document IS NOT NULL", namespace, version).Scan(&text, &sum)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrNotFound
	}
	if err != nil {
		return "", err
	}
	if h := sha256.Sum256([]byte(text)); string(h[:]) != string(sum) {
		return "", fmt.Errorf("version %d of %s is damaged", version, namespace)
	}
	return text, nil
}

// History returns changes of a namespace from the newest on, at most 100, all
// older than a revision unless that is 0.
func (s *Store) History(ctx context.Context, namespace string, before int64) ([]Change, error) {
	rows, err := s.pool.Query(ctx, "SELECT "+columns+` FROM seki_control.change
		WHERE namespace = $1 AND ($2 = 0 OR revision < $2) ORDER BY revision DESC LIMIT 100`, namespace, before)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (c Change, err error) { return c, row.Scan(c.fields()...) })
}
