# 06: M1 — Skeleton Go, config, bootstrap

Status: ready-for-human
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
