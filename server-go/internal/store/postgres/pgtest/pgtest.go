// Package pgtest provisions isolated real PostgreSQL databases for integration tests.
package pgtest

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	tcpostgres "github.com/testcontainers/testcontainers-go/modules/postgres"

	pgstore "github.com/bangbang/server-go/internal/store/postgres"
)

type clusterState struct {
	once    sync.Once
	baseURL string
	err     error
	seq     atomic.Int64
}

var shared clusterState

func getBaseURL(t *testing.T) string {
	t.Helper()
	if envURL := os.Getenv("BB_TEST_DATABASE_URL"); envURL != "" {
		return envURL
	}

	shared.once.Do(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
		defer cancel()

		ctr, err := tcpostgres.Run(
			ctx,
			"postgres:17-alpine",
			tcpostgres.WithDatabase("postgres"),
			tcpostgres.WithUsername("postgres"),
			tcpostgres.WithPassword("postgres"),
			tcpostgres.BasicWaitStrategies(),
		)
		if err != nil {
			shared.err = fmt.Errorf("start postgres testcontainer: %w", err)
			return
		}
		connStr, err := ctr.ConnectionString(ctx, "sslmode=disable")
		if err != nil {
			shared.err = fmt.Errorf("postgres container connection string: %w", err)
			return
		}
		shared.baseURL = connStr
	})

	if shared.err != nil {
		t.Fatalf("postgres test harness init failed: %v", shared.err)
	}
	return shared.baseURL
}

// OpenTestDB creates an isolated database on the test PostgreSQL cluster, applies all
// migrations, and returns an open pgxpool.Pool alongside its connection URL.
func OpenTestDB(t *testing.T) (*pgxpool.Pool, string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	adminURL := getBaseURL(t)
	adminConn, err := pgx.Connect(ctx, adminURL)
	if err != nil {
		t.Fatalf("connect admin postgres: %v", err)
	}
	defer func() { _ = adminConn.Close(context.Background()) }()

	dbName := fmt.Sprintf("bb_test_%d_%d", os.Getpid(), shared.seq.Add(1))
	if _, err := adminConn.Exec(ctx, "CREATE DATABASE "+pgx.Identifier{dbName}.Sanitize()); err != nil {
		t.Fatalf("create test database %s: %v", dbName, err)
	}

	dbURL, err := replaceDatabaseName(adminURL, dbName)
	if err != nil {
		t.Fatalf("build test database URL: %v", err)
	}

	if err := pgstore.MigrateUp(ctx, dbURL); err != nil {
		t.Fatalf("migrate test database %s: %v", dbName, err)
	}

	pool, err := pgstore.Open(ctx, dbURL, pgstore.DefaultPoolConfig())
	if err != nil {
		t.Fatalf("open test pool %s: %v", dbName, err)
	}

	t.Cleanup(func() {
		pool.Close()
		cleanCtx, cleanCancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cleanCancel()
		cleanConn, err := pgx.Connect(cleanCtx, adminURL)
		if err == nil {
			_, _ = cleanConn.Exec(cleanCtx, "DROP DATABASE IF EXISTS "+pgx.Identifier{dbName}.Sanitize()+" WITH (FORCE)")
			_ = cleanConn.Close(cleanCtx)
		}
	})

	return pool, dbURL
}

func replaceDatabaseName(rawURL, dbName string) (string, error) {
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return "", err
	}
	parsed.Path = "/" + dbName
	return parsed.String(), nil
}
