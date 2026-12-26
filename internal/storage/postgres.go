package storage

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Siddhesh-source/seki/internal/algorithm"
	"github.com/Siddhesh-source/seki/internal/policy"
)

// PostgresOptions say where PostgreSQL is. The DSN names all servers; the pool
// finds the one that accepts writes.
type PostgresOptions struct {
	DSN     string
	Pool    int
	Timeout time.Duration // to connect; the caller limits each decision
}

// Postgres offers the strict profile: what it has acknowledged is on two
// servers.
type Postgres struct{ pool *pgxpool.Pool }

// InstallPostgres creates or upgrades the schema. Old and new nodes can use it
// at the same time.
func InstallPostgres(ctx context.Context, dsn string) error {
	c, err := pgx.Connect(ctx, dsn)
	if err != nil {
		return err
	}
	defer c.Close(context.WithoutCancel(ctx))
	return pgx.BeginFunc(ctx, c, func(tx pgx.Tx) error {
		// Two at once would fail on the same function.
		if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtext('seki schema'))"); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, algorithm.PostgresSchema, pgx.QueryExecModeSimpleProtocol)
		return err
	})
}

const unconfirmed = "seki: commit was not confirmed"

// OpenPostgres returns a PostgreSQL that has passed its check.
func OpenPostgres(ctx context.Context, o PostgresOptions) (*Postgres, error) {
	p, err := NewPostgres(ctx, o)
	if err != nil {
		return nil, err
	}
	if err := p.Check(ctx); err != nil {
		return nil, errors.Join(err, p.Close())
	}
	return p, nil
}

// NewPostgres connects when it is used first.
func NewPostgres(ctx context.Context, o PostgresOptions) (*Postgres, error) {
	if o.Pool < 1 || o.Timeout <= 0 {
		return nil, errors.New("postgres needs a pool size and a timeout")
	}
	c, err := pgxpool.ParseConfig(o.DSN)
	if err != nil {
		return nil, err
	}
	c.MaxConns = int32(o.Pool)
	c.MinIdleConns = int32(o.Pool+3) / 4 // a far server takes several journeys to connect
	c.ConnConfig.ConnectTimeout = o.Timeout
	c.PingTimeout = o.Timeout
	c.ConnConfig.ValidateConnect = pgconn.ValidateConnectTargetSessionAttrsReadWrite
	for name, value := range map[string]string{
		"application_name": "seki",
		// Whatever the role or the database sets by default.
		"synchronous_commit":            "on",
		"default_transaction_isolation": "read committed",
		"client_min_messages":           "warning",
	} {
		c.ConnConfig.RuntimeParams[name] = value
	}
	// If the wait for the standby is broken off, PostgreSQL reports success
	// with a warning. The commit is then on one server only.
	c.ConnConfig.OnNotice = func(c *pgconn.PgConn, n *pgconn.Notice) {
		// It has no code of its own, and nothing else here gives a warning.
		if n.SeverityUnlocalized == "WARNING" {
			c.CustomData()[unconfirmed] = true
		}
	}
	pool, err := pgxpool.NewWithConfig(ctx, c)
	if err != nil {
		return nil, err
	}
	return &Postgres{pool}, nil
}

// Check implements Backend. Commits have to wait for a standby.
func (p *Postgres) Check(ctx context.Context) error {
	_, err := p.pool.Exec(ctx, "SELECT seki.strict_1()")
	return strict(err)
}

func strict(err error) error {
	var pg *pgconn.PgError
	if errors.As(err, &pg) && pg.Code == "SK001" {
		return fmt.Errorf("%w: %s", ErrUnsafe, pg.Message)
	}
	return err
}

// use runs one statement on a connection, and believes it only if the standby
// has confirmed the commit.
func (p *Postgres) use(ctx context.Context, f func(*pgxpool.Conn) error) error {
	c, err := p.pool.Acquire(ctx)
	if err != nil {
		return err
	}
	defer c.Release()
	raw := c.Conn().PgConn()
	delete(raw.CustomData(), unconfirmed)
	if err := f(c); err != nil {
		return strict(err)
	}
	if raw.CustomData()[unconfirmed] != nil {
		return errors.New("the commit may be on one server only")
	}
	return nil
}

// Decide implements Backend.
func (p *Postgres) Decide(ctx context.Context, r algorithm.Request) (a algorithm.Answer, err error) {
	err = p.use(ctx, func(c *pgxpool.Conn) (err error) {
		a, err = algorithm.DecideSQL(ctx, c, r)
		return err
	})
	if err != nil {
		return algorithm.Answer{}, err
	}
	return a, nil
}

// GiveBack implements Backend.
func (p *Postgres) GiveBack(ctx context.Context, r algorithm.Request, a algorithm.Answer) (done bool, err error) {
	err = p.use(ctx, func(c *pgxpool.Conn) (err error) {
		done, err = algorithm.GiveBackSQL(ctx, c, r, a)
		return err
	})
	return done && err == nil, err
}

// Clean removes some rows that no longer matter, and says how many.
func (p *Postgres) Clean(ctx context.Context) (n int64, err error) {
	return n, p.pool.QueryRow(ctx, "SELECT seki.clean_1()").Scan(&n)
}

// Profile implements Backend.
func (p *Postgres) Profile() policy.Profile { return policy.Strict }

// OnePartition implements Backend.
func (p *Postgres) OnePartition() bool { return false }

// Close implements Backend.
func (p *Postgres) Close() error {
	p.pool.Close()
	return nil
}
