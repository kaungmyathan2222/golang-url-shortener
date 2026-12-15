package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	_ "github.com/jackc/pgx/v5/stdlib" // registers the "pgx" database/sql driver
)

// uniqueViolation is PostgreSQL's SQLSTATE for a broken unique constraint.
// https://www.postgresql.org/docs/current/errcodes-appendix.html
const uniqueViolation = "23505"

// queryTimeout bounds every statement this store runs.
//
// shortcut: Store's methods take no context, so a caller that hangs up cannot
// cancel its query — this timeout is the only bound. Keeping the interface
// unchanged is deliberate: the README promises that swapping in Postgres costs
// no test changes. Add ctx to Store when a handler genuinely needs to cancel.
const queryTimeout = 5 * time.Second

// PostgresStore keeps links in a table instead of a map. The no-overwrite rule
// that MemoryStore enforces with a mutex is enforced here by the primary key:
// two servers racing on the same code cannot both win, which a mutex inside one
// process could never guarantee.
type PostgresStore struct {
	db *sql.DB
}

// NewPostgresStore connects, verifies the connection and creates the table if
// it is missing. It returns an error rather than a half-working store: a server
// that boots without its database only fails later, in front of a user.
func NewPostgresStore(ctx context.Context, dsn string) (*PostgresStore, error) {
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		return nil, fmt.Errorf("open database: %w", err)
	}

	// sql.Open is lazy — it has not talked to Postgres yet. Ping is what turns
	// a bad DSN or a down database into an error now instead of on first use.
	pingCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := db.PingContext(pingCtx); err != nil {
		db.Close()
		return nil, fmt.Errorf("ping database: %w", err)
	}

	// Postgres' own default is 100 connections for the whole server, shared by
	// every client. Capping here keeps one app from exhausting it.
	db.SetMaxOpenConns(10)
	db.SetMaxIdleConns(5)
	db.SetConnMaxLifetime(time.Hour)

	store := &PostgresStore{db: db}
	if err := store.migrate(ctx); err != nil {
		db.Close()
		return nil, err
	}
	return store, nil
}

// migrate is the whole schema.
//
// shortcut: CREATE TABLE IF NOT EXISTS at boot, which cannot express a second
// change (a new column, an index, a rename) — move to numbered migration files
// the first time the schema has to change under a running deployment.
func (store *PostgresStore) migrate(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()

	const schema = `
		CREATE TABLE IF NOT EXISTS links (
			code       TEXT PRIMARY KEY,
			url        TEXT NOT NULL,
			created_at TIMESTAMPTZ NOT NULL DEFAULT now()
		)`
	if _, err := store.db.ExecContext(ctx, schema); err != nil {
		return fmt.Errorf("create links table: %w", err)
	}
	return nil
}

func (store *PostgresStore) Get(code string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), queryTimeout)
	defer cancel()

	var url string
	err := store.db.QueryRowContext(ctx, `SELECT url FROM links WHERE code = $1`, code).Scan(&url)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	if err != nil {
		return "", fmt.Errorf("select link: %w", err)
	}
	return url, nil
}

func (store *PostgresStore) Save(code, url string) error {
	ctx, cancel := context.WithTimeout(context.Background(), queryTimeout)
	defer cancel()

	_, err := store.db.ExecContext(ctx,
		`INSERT INTO links (code, url) VALUES ($1, $2)`, code, url)

	// A plain INSERT, not ON CONFLICT DO NOTHING: the collision has to surface
	// as ErrCodeTaken so the handler's retry loop can pick a new code. Silently
	// doing nothing would hand the caller a code pointing at someone else's URL.
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == uniqueViolation {
		return ErrCodeTaken
	}
	if err != nil {
		return fmt.Errorf("insert link: %w", err)
	}
	return nil
}

// Close releases the pool. main calls it through io.Closer, so Store itself
// stays a two-method interface that MemoryStore can satisfy without a no-op.
func (store *PostgresStore) Close() error { return store.db.Close() }
