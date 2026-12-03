package lobby

import (
	"context"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

type batchQueueDBTX struct {
	batch *pgx.Batch
}

func (b *batchQueueDBTX) Exec(_ context.Context, sql string, args ...interface{}) (pgconn.CommandTag, error) {
	b.batch.Queue(sql, args...)
	return pgconn.CommandTag{}, nil
}

func (b *batchQueueDBTX) Query(_ context.Context, sql string, args ...interface{}) (pgx.Rows, error) {
	b.batch.Queue(sql, args...)
	return noopRows{}, nil
}

func (b *batchQueueDBTX) QueryRow(_ context.Context, sql string, args ...interface{}) pgx.Row {
	b.batch.Queue(sql, args...)
	return noopRow{}
}

type noopRow struct{}

func (noopRow) Scan(...any) error { return pgx.ErrNoRows }

type noopRows struct {
	pgx.Rows
}

func (noopRows) Close()                                       {}
func (noopRows) Err() error                                   { return nil }
func (noopRows) CommandTag() pgconn.CommandTag                { return pgconn.CommandTag{} }
func (noopRows) FieldDescriptions() []pgconn.FieldDescription { return nil }
func (noopRows) Next() bool                                   { return false }
func (noopRows) Scan(...any) error                            { return pgx.ErrNoRows }
func (noopRows) Values() ([]any, error)                       { return nil, nil }
func (noopRows) RawValues() [][]byte                          { return nil }
func (noopRows) Conn() *pgx.Conn                              { return nil }

type batchReplayDBTX struct {
	br pgx.BatchResults
}

func (r *batchReplayDBTX) Exec(context.Context, string, ...interface{}) (pgconn.CommandTag, error) {
	return r.br.Exec()
}

func (r *batchReplayDBTX) Query(context.Context, string, ...interface{}) (pgx.Rows, error) {
	return r.br.Query()
}

func (r *batchReplayDBTX) QueryRow(context.Context, string, ...interface{}) pgx.Row {
	return r.br.QueryRow()
}
