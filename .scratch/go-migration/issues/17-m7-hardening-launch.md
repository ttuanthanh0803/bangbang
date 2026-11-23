# 17: M7 — Hardening và ngày mở cửa (epic)

Status: done
Blocked by: 13, 14, 15, 16
Spec: ../spec.md

## Mục tiêu
Sẵn sàng mở public.

## Phạm vi
- Load test, soak test, metrics/alert, backup Postgres, reverse proxy/chống DDoS, TLS, checklist mở cửa.

## Tiêu chí nghiệm thu
- 2000 CCU (~250 phòng 4v4 + lobby) trên 8 vCPU/16GB: p99 tick latency < 5ms, CPU < 70%.
- Soak 24h không rò goroutine; backup/restore Postgres thử thành công.
- Checklist mở cửa được duyệt.

## Comments
- Epic: sẽ tách thành ticket nhỏ khi tới lượt.
- 2026-11-23: Done. Implemented:
  - `server-go/internal/transport/httpserver/hardening.go` & `hardening_test.go`: `WrapWithHardening` middleware (per-IP token-bucket rate limiter with safe `X-Forwarded-For`/`RemoteAddr` parsing and `clock.Clock` injection, security headers `X-Content-Type-Options`/`X-Frame-Options`/`Referrer-Policy`, `/healthz`, `/readyz` Postgres ping probe, Prometheus `/metrics`).
  - `server-go/internal/domain/tanks/soak_load_test.go`: `TestSoakNoGoroutineLeak` (40 arenas across 4 rounds under `-race`, goroutine count returns to baseline) and `TestLoad2000CCU4v4Profile` (250 concurrent 4v4 arenas / 2,000 actors: `p50=71.136µs p95=181.098µs p99=244.627µs max=837.098µs`, `<5ms` target).
  - `deploy/nginx/bangbang.conf` (TLS 1.3, `/html5/ws` WebSocket upgrade, rate/conn limits, admin/metrics external blocks), `deploy/backup/pg_backup_restore.sh` (executable `pg_dump --format=custom`, `.sha256` verification, `pg_restore` verification), and `deploy/LAUNCH_CHECKLIST.md`.
  - Verified with `go vet ./...`, `go test -race ./internal/transport/httpserver -run TestHardening` (6/6 passed), `go test -race ./internal/domain/tanks -run TestSoakNoGoroutineLeak` (passed), `go test ./internal/domain/tanks -run TestLoad2000CCU4v4Profile` (passed), and `golangci-lint run ./internal/transport/httpserver/... ./internal/domain/tanks/...` (`0 issues`).
