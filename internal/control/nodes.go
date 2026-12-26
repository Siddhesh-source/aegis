package control

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
)

// newest returns what every namespace runs. It looks at one row of each, not at
// their history.
func (s *Store) newest(ctx context.Context) ([]State, error) {
	rows, err := s.pool.Query(ctx, `WITH RECURSIVE n AS (
			(SELECT namespace FROM seki_control.change ORDER BY namespace LIMIT 1)
			UNION ALL
			SELECT (SELECT c.namespace FROM seki_control.change c WHERE c.namespace > n.namespace ORDER BY c.namespace LIMIT 1)
			FROM n WHERE n.namespace IS NOT NULL)
		SELECT c.* FROM n CROSS JOIN LATERAL (
			SELECT `+columns+` FROM seki_control.change WHERE namespace = n.namespace ORDER BY revision DESC LIMIT 1) c`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (State, error) {
		var c Change
		err := row.Scan(c.fields()...)
		return c.State, err
	})
}

// Node is what a node last said of itself.
type Node struct {
	Name    string           `json:"name"`
	Runs    map[string]int64 `json:"runs"`              // namespace to revision
	Problem string           `json:"problem,omitempty"` // why it does not run the newest
	At      time.Time        `json:"at"`
}

func (s *Store) report(ctx context.Context, name string, runs map[string]int64, problem string) error {
	_, err := s.pool.Exec(ctx, `INSERT INTO seki_control.node (name, runs, problem) VALUES ($1, $2, $3)
		ON CONFLICT (name) DO UPDATE SET runs = excluded.runs, problem = excluded.problem, at = clock_timestamp()`, name, runs, problem)
	return err
}

// Nodes returns those that were there in the last minute.
func (s *Store) Nodes(ctx context.Context) ([]Node, error) {
	rows, err := s.pool.Query(ctx, "SELECT name, runs, problem, at FROM seki_control.node WHERE at > now() - interval '1 minute' ORDER BY name")
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[Node])
}
