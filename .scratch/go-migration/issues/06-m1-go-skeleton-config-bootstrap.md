# 06: M1 — Skeleton Go, config, bootstrap

Status: done
Spec: ../spec.md

## Mục tiêu
Khung chạy được của server Go.

## Phạm vi
- `server-go/` theo layout trong spec §3: `cmd/bangbang-server`, `internal/{bootstrap,config,clock}`, Makefile (build, test, race, lint).
- Flags/env, `log/slog`, graceful shutdown (`signal.NotifyContext` + `errgroup`), `/health` tương thích `launcher.py`.
- Clock Real + Fake.

## Tiêu chí nghiệm thu
- `make build` tạo binary; `./bangbang-server` trả `/health` OK và thoát sạch khi SIGTERM.
- `go vet ./... && go test -race ./...` pass.

## Comments
- Cần cài Go 1.24+ (và Docker nếu ticket dùng Postgres) trước khi giao cho agent; hiện chưa có `go` trong môi trường.
- 2026-11-22: Đã cài Go `go1.27.4` và hoàn tất skeleton `server-go/` (`cmd/bangbang-server`, `internal/{config,clock,bootstrap}`, `Makefile`, `.golangci.yml`). `make build && make check` (`go vet`, `go test -race`, `golangci-lint` 0 issues) và smoke test `./bangbang-server` (`/health` + `SIGTERM` exit 0) đều pass.
