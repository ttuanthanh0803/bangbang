// Package postgres provides PostgreSQL connection pooling, goose migrations,
// and atomic transaction helpers around sqlc-generated queries.
package postgres

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	_ "github.com/jackc/pgx/v5/stdlib" // Register "pgx" database/sql driver for goose.
	"github.com/pressly/goose/v3"

	"github.com/bangbang/server-go/internal/store/postgres/sqlcdb"
	"github.com/bangbang/server-go/migrations"
)

// PoolConfig configures pgxpool limits.
type PoolConfig struct {
	MaxConns        int32
	MaxConnLifetime time.Duration
	MaxConnIdleTime time.Duration
}

// DefaultPoolConfig returns sensible production defaults for pgxpool.
func DefaultPoolConfig() PoolConfig {
	return PoolConfig{
		MaxConns:        80,
		MaxConnLifetime: 30 * time.Minute,
		MaxConnIdleTime: 5 * time.Minute,
	}
}

// Open parses databaseURL, applies pool tuning, and verifies connectivity via Ping.
func Open(ctx context.Context, databaseURL string, cfg PoolConfig) (*pgxpool.Pool, error) {
	if databaseURL == "" {
		return nil, errors.New("database URL is required")
	}
	parsed, err := pgxpool.ParseConfig(databaseURL)
	if err != nil {
		return nil, fmt.Errorf("parse database URL: %w", err)
	}
	if cfg.MaxConns > 0 {
		parsed.MaxConns = cfg.MaxConns
	}
	if cfg.MaxConnLifetime > 0 {
		parsed.MaxConnLifetime = cfg.MaxConnLifetime
	}
	if cfg.MaxConnIdleTime > 0 {
		parsed.MaxConnIdleTime = cfg.MaxConnIdleTime
	}

	pool, err := pgxpool.NewWithConfig(ctx, parsed)
	if err != nil {
		return nil, fmt.Errorf("create pgx pool: %w", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("ping postgres: %w", err)
	}
	return pool, nil
}

// MigrateUp applies all embedded SQL migrations to the target database.
func MigrateUp(ctx context.Context, databaseURL string) error {
	db, provider, err := newGooseProvider(databaseURL)
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()

	if _, err := provider.Up(ctx); err != nil {
		return fmt.Errorf("goose up: %w", err)
	}
	return nil
}

// MigrateDown rolls back all embedded SQL migrations down to version 0.
func MigrateDown(ctx context.Context, databaseURL string) error {
	db, provider, err := newGooseProvider(databaseURL)
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()

	if _, err := provider.DownTo(ctx, 0); err != nil {
		return fmt.Errorf("goose down: %w", err)
	}
	return nil
}

func newGooseProvider(databaseURL string) (*sql.DB, *goose.Provider, error) {
	if databaseURL == "" {
		return nil, nil, errors.New("database URL is required")
	}
	db, err := sql.Open("pgx", databaseURL)
	if err != nil {
		return nil, nil, fmt.Errorf("open sql db: %w", err)
	}
	provider, err := goose.NewProvider(goose.DialectPostgres, db, migrations.FS)
	if err != nil {
		_ = db.Close()
		return nil, nil, fmt.Errorf("create goose provider: %w", err)
	}
	return db, provider, nil
}

// WithTx executes fn inside a single PostgreSQL transaction, binding sqlcdb.Queries to the tx.
func WithTx(ctx context.Context, pool *pgxpool.Pool, fn func(context.Context, *sqlcdb.Queries) error) error {
	return WithTxOptions(ctx, pool, pgx.TxOptions{}, fn)
}

// WithTxOptions executes fn inside a single PostgreSQL transaction with explicit pgx.TxOptions.
func WithTxOptions(ctx context.Context, pool *pgxpool.Pool, opts pgx.TxOptions, fn func(context.Context, *sqlcdb.Queries) error) error {
	if pool == nil {
		return errors.New("postgres pool is required")
	}
	tx, err := pool.BeginTx(ctx, opts)
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback(context.Background())
		}
	}()

	q := sqlcdb.New(tx)
	if err := fn(ctx, q); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit tx: %w", err)
	}
	committed = true
	return nil
}

// IsRetryableTxError reports whether err is a transient PostgreSQL serialization
// failure (SQLSTATE 40001) or deadlock detected (SQLSTATE 40P01).
func IsRetryableTxError(err error) bool {
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) {
		return false
	}
	return pgErr.Code == "40001" || pgErr.Code == "40P01"
}

// WithTxRetry executes fn inside a transaction, retrying on transient serialization
// or deadlock errors up to maxAttempts times (minimum 1 attempt).
func WithTxRetry(ctx context.Context, pool *pgxpool.Pool, opts pgx.TxOptions, maxAttempts int, fn func(context.Context, *sqlcdb.Queries) error) error {
	if maxAttempts < 1 {
		maxAttempts = 1
	}
	var err error
	for attempt := 0; attempt < maxAttempts; attempt++ {
		if err = ctx.Err(); err != nil {
			return err
		}
		err = WithTxOptions(ctx, pool, opts, fn)
		if err == nil || !IsRetryableTxError(err) || attempt+1 >= maxAttempts {
			return err
		}
	}
	return err
}
