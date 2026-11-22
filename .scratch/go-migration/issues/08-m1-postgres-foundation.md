# 08: M1 — Nền Postgres (pgx, sqlc, goose, testcontainers)

Status: ready-for-human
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
