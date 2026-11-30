package postgres_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	pgstore "github.com/bangbang/server-go/internal/store/postgres"
	"github.com/bangbang/server-go/internal/store/postgres/pgtest"
	"github.com/bangbang/server-go/internal/store/postgres/sqlcdb"
)

func TestMigrationsUpDownRoundTrip(t *testing.T) {
	if got := pgstore.DefaultPoolConfig().MaxConns; got != 80 {
		t.Fatalf("DefaultPoolConfig().MaxConns = %d, want 80", got)
	}
	pool, dbURL := pgtest.OpenTestDB(t)
	pool.Close()

	ctx := context.Background()
	if err := pgstore.MigrateDown(ctx, dbURL); err != nil {
		t.Fatalf("MigrateDown failed: %v", err)
	}
	if err := pgstore.MigrateUp(ctx, dbURL); err != nil {
		t.Fatalf("MigrateUp after down failed: %v", err)
	}

	reopened, err := pgstore.Open(ctx, dbURL, pgstore.DefaultPoolConfig())
	if err != nil {
		t.Fatalf("reopen pool after round-trip failed: %v", err)
	}
	defer reopened.Close()

	q := sqlcdb.New(reopened)
	if _, err := q.GetUserByUsername(ctx, "nonexistent"); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("expected ErrNoRows after migration round-trip, got %v", err)
	}
}

func TestUsersSessionsAndLedgerCRUDAndTx(t *testing.T) {
	pool, _ := pgtest.OpenTestDB(t)
	ctx := context.Background()
	q := sqlcdb.New(pool)

	user, err := q.CreateUser(ctx, sqlcdb.CreateUserParams{
		Username:     "tanker_one",
		PasswordHash: "$argon2id$v=19$m=65536,t=2,p=1$salt$hash",
	})
	if err != nil {
		t.Fatalf("CreateUser failed: %v", err)
	}
	if user.Username != "tanker_one" || user.Disabled {
		t.Fatalf("unexpected created user: %+v", user)
	}

	// Duplicate username must fail cleanly.
	if _, err := q.CreateUser(ctx, sqlcdb.CreateUserParams{
		Username:     "tanker_one",
		PasswordHash: "other",
	}); err == nil {
		t.Fatal("expected duplicate user error, got nil")
	}

	now := time.Now().UTC()
	_, err = q.CreateSession(ctx, sqlcdb.CreateSessionParams{
		Token:     "tok-1",
		Username:  "tanker_one",
		Cookie:    "cookie-1",
		ExpiresAt: now.Add(time.Hour),
	})
	if err != nil {
		t.Fatalf("CreateSession failed: %v", err)
	}

	sessByCookie, err := q.GetSessionByCookie(ctx, sqlcdb.GetSessionByCookieParams{
		Cookie:    "cookie-1",
		ExpiresAt: now,
	})
	if err != nil || sessByCookie.Token != "tok-1" {
		t.Fatalf("GetSessionByCookie = (%+v, %v)", sessByCookie, err)
	}

	sessByToken, err := q.GetSessionByToken(ctx, sqlcdb.GetSessionByTokenParams{
		Token:     "tok-1",
		ExpiresAt: now,
	})
	if err != nil || sessByToken.Cookie != "cookie-1" {
		t.Fatalf("GetSessionByToken = (%+v, %v)", sessByToken, err)
	}

	// Verify WithTx rollback leaves no partial ledger rows.
	sentinelErr := errors.New("abort tx")
	err = pgstore.WithTx(ctx, pool, func(ctx context.Context, txq *sqlcdb.Queries) error {
		if _, err := txq.InsertLedgerEntry(ctx, sqlcdb.InsertLedgerEntryParams{
			ProfileID:    30000800,
			Currency:     "gold",
			Delta:        1000,
			BalanceAfter: 1000,
			Reason:       "rollback_test",
			RefID:        "ref-rollback-1",
		}); err != nil {
			return err
		}
		return sentinelErr
	})
	if !errors.Is(err, sentinelErr) {
		t.Fatalf("expected sentinelErr, got %v", err)
	}

	rows, err := q.ListLedgerByProfile(ctx, sqlcdb.ListLedgerByProfileParams{
		ProfileID: 30000800,
		Limit:     10,
	})
	if err != nil || len(rows) != 0 {
		t.Fatalf("expected 0 ledger rows after rollback, got %d (err=%v)", len(rows), err)
	}

	// Verify WithTx commit + idempotent ref_id + non-negative check constraint.
	if err := pgstore.WithTx(ctx, pool, func(ctx context.Context, txq *sqlcdb.Queries) error {
		_, err := txq.InsertLedgerEntry(ctx, sqlcdb.InsertLedgerEntryParams{
			ProfileID:    30000800,
			Currency:     "gold",
			Delta:        1000,
			BalanceAfter: 1000,
			Reason:       "starter_grant",
			RefID:        "ref-commit-1",
		})
		return err
	}); err != nil {
		t.Fatalf("WithTx commit failed: %v", err)
	}

	if _, err := q.InsertLedgerEntry(ctx, sqlcdb.InsertLedgerEntryParams{
		ProfileID:    30000800,
		Currency:     "gold",
		Delta:        500,
		BalanceAfter: 1500,
		Reason:       "dup_ref",
		RefID:        "ref-commit-1",
	}); err == nil {
		t.Fatal("expected duplicate ref_id constraint error, got nil")
	}

	if _, err := q.InsertLedgerEntry(ctx, sqlcdb.InsertLedgerEntryParams{
		ProfileID:    30000800,
		Currency:     "gold",
		Delta:        -2000,
		BalanceAfter: -1,
		Reason:       "negative_balance",
		RefID:        "ref-negative",
	}); err == nil {
		t.Fatal("expected negative balance check constraint error, got nil")
	}

	deleted, err := q.DeleteSessionByCookie(ctx, "cookie-1")
	if err != nil || deleted != 1 {
		t.Fatalf("DeleteSessionByCookie = (%d, %v), want (1, nil)", deleted, err)
	}
}

func TestWithTxOptionsAndRetry(t *testing.T) {
	pool, _ := pgtest.OpenTestDB(t)
	ctx := context.Background()

	// IsRetryableTxError checks SQLSTATE 40001 and 40P01.
	if !pgstore.IsRetryableTxError(&pgconn.PgError{Code: "40001"}) {
		t.Fatal("expected 40001 to be retryable")
	}
	if !pgstore.IsRetryableTxError(&pgconn.PgError{Code: "40P01"}) {
		t.Fatal("expected 40P01 to be retryable")
	}
	if pgstore.IsRetryableTxError(&pgconn.PgError{Code: "23505"}) {
		t.Fatal("expected 23505 not to be retryable")
	}

	// ReadOnly transaction rejects writes.
	err := pgstore.WithTxOptions(ctx, pool, pgx.TxOptions{AccessMode: pgx.ReadOnly}, func(ctx context.Context, txq *sqlcdb.Queries) error {
		_, err := txq.CreateUser(ctx, sqlcdb.CreateUserParams{
			Username:     "readonly_user",
			PasswordHash: "hash",
		})
		return err
	})
	if err == nil {
		t.Fatal("expected error writing inside ReadOnly tx")
	}

	// WithTxRetry retries transient deadlock/serialization errors and succeeds.
	attempts := 0
	err = pgstore.WithTxRetry(ctx, pool, pgx.TxOptions{IsoLevel: pgx.Serializable}, 3, func(ctx context.Context, txq *sqlcdb.Queries) error {
		attempts++
		if attempts == 1 {
			return &pgconn.PgError{Code: "40P01"}
		}
		_, err := txq.CreateUser(ctx, sqlcdb.CreateUserParams{
			Username:     "retry_user",
			PasswordHash: "hash",
		})
		return err
	})
	if err != nil {
		t.Fatalf("WithTxRetry failed: %v", err)
	}
	if attempts != 2 {
		t.Fatalf("expected 2 attempts, got %d", attempts)
	}
}
