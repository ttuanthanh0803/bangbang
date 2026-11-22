# 08: M1 — Nền Postgres (pgx, sqlc, goose, testcontainers)

Status: done
Blocked by: 06
Spec: ../spec.md

## Mục tiêu
Hạ tầng DB cho dữ liệu người chơi (ADR-0002).

## Phạm vi
- Kết nối `pgx/v5` pool, helper transaction, `goose` migrations, `sqlc.yaml`.
- Migration đầu: `users`, `sessions`, bảng `ledger`.
- Test harness dùng Postgres thật (testcontainers/docker).
- Không dựng lớp Repository trừu tượng.

## Tiêu chí nghiệm thu
- `make migrate-up` rồi `go test -race ./internal/store/...` pass trên Postgres thật.
- Migration up/down chạy được.

## Comments
- Cần cài Go 1.24+ (và Docker nếu ticket dùng Postgres) trước khi giao cho agent; hiện chưa có `go` trong môi trường.
- 2026-11-22: Environment check (`go1.27.4`, `sqlc v1.31.1`, `goose v3.30.1`, `docker 29.1.3` installed), nhưng user `ttuanthanh` chưa có quyền truy cập `/var/run/docker.sock` (`permission denied`) và chưa có PostgreSQL server chạy trên `:5432`. Cần cấp quyền docker (`sudo usermod -aG docker $USER`) hoặc cung cấp `BB_TEST_DATABASE_URL` để chạy test Postgres thật.
- 2026-11-22 (Done): Đã cấp quyền Docker (qua reboot) và hoàn thành nền Postgres:
  - `server-go/migrations/00001_init_auth_ledger.sql` + `migrations/embed.go` (bảng `users`, `sessions`, `ledger` với index và check constraint `balance_after >= 0` + `ref_id` UNIQUE).
  - `server-go/sqlc.yaml` (`pgx/v5`, map `timestamptz` -> `time.Time`) + `internal/store/postgres/queries/auth_ledger.sql` + code sinh tại `internal/store/postgres/sqlcdb/`.
  - `server-go/internal/store/postgres/db.go` (`Open` `pgxpool`, `MigrateUp`/`MigrateDown` dùng `goose.NewProvider` không global state, `WithTx` atomic helper) và `Makefile` targets (`sqlc`, `migrate-up`, `migrate-down`).
  - `server-go/internal/store/postgres/pgtest/pgtest.go` + `db_test.go` chạy test trên PostgreSQL 17 thật (`postgres:17-alpine` testcontainer): `go test -race -v ./internal/store/... ./internal/config/...` và `golangci-lint run ./internal/store/... ./internal/config/... ./migrations/...` pass (0 issues).
