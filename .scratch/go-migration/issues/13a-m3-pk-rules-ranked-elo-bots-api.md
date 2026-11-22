# 13a: M3 — PK Rules, Ranked ELO & Scoped `/api/bots` API

Status: done
Blocked by: 12
Parent: 13
Spec: ../spec.md

## Mục tiêu
Port luật tính điểm/kết toán PK (`pk_rules.py`), mô hình Ranked ELO + mùa giải + kết toán nguyên tử nhiều người chơi trong 1 Postgres transaction (`ranked_matches.py`), và API cấu hình bot HTTP giới hạn phạm vi chỉ cho phòng tập/custom (ADR-0008).

## Phạm vi
- Migration `00004_ranked_and_bot_setup.sql` (`rank_seasons`, `rank_entries`, `match_history`, `custom_bot_setups`) + `sqlc` queries.
- Package `internal/domain/modes` (`pk_rules.go`): map duration, thống kê 21 cột, ghi nhận HP/structure damage, assist 5s, multi-kill 8s, kill feed `S1566`, scoreboard `S1561`, settlement `S1708` (MVP hữu tỷ chính xác), reflection compliance (`arena.Deadline`).
- Package `internal/domain/ranked` (`ranked.go`): 17 hạng mục (`Đồng I`..`Chỉ Huy`), chu kỳ mùa 14 ngày UTC+7, delta ELO (+150/-15/0, sàn 1000, trần 32767), bot seed tier offset -1, chọn AI PRO V3 từ Kim Cương trở lên, gói `S85`.
- Package `internal/domain/bots` (`setup.go`): cấu hình bot, 91 tên tank AI, validation `bot_setup`, isolation gate `EffectiveRoomSetup` (chỉ áp dụng cho phòng tập/custom, tuyệt đối bỏ qua trong Ranked & PvP công khai theo ADR-0008).
- `internal/app/battle/ranked_commit.go`: kết toán Ranked đa người chơi trong 1 transaction Postgres (lock theo thứ tự `profile_id` tăng dần, idempotent theo `match_uuid`, cập nhật `rank_entries`/`profiles`/`ledger`/`match_history`), brief & leaderboard (top-10 `>= 1800` Thách Đấu).
- `internal/transport/httpserver/bots.go`: `POST /api/bots/get` và `POST /api/bots/save` có xác thực cookie session.

## Tiêu chí nghiệm thu
- Unit test đầy đủ cho `modes` (PK stats/MVP/wire), `ranked` (tier/season/PRO V3/S85), `bots` (validation/ADR-0008 isolation).
- Test Postgres thật (`testcontainers`) xác nhận 2 tài khoản cùng trận Ranked cập nhật ELO + currency + ledger + lịch sử 20 trận trong 1 transaction, idempotent khi trùng `match_uuid`.
- HTTP test `/api/bots/get|save` với session thật và 401/400 guard.
- `make check` pass (`0 issues`).

## Kết quả nghiệm thu
- `sqlc generate` tạo thành công `internal/store/postgres/sqlcdb/ranked.sql.go` từ `00004_ranked_and_bot_setup.sql` và `ranked.sql`.
- `make check` (`go vet ./...`, `go test -race ./...`, `golangci-lint run ./...`): **PASS (`0 issues`)**, bao gồm unit test `internal/domain/modes`, `internal/domain/ranked`, `internal/domain/bots` (reflection `arena.ValidateNoUnregisteredTimeFields`, rational MVP, S85/S1566/S1561/S1708, ADR-0008 room isolation) và integration test Postgres thật (`testcontainers`) cho `internal/app/battle` (`SettleSharedMatch` 2 người chơi trong 1 transaction, idempotency tuần tự + song song, cắt lịch sử 20 trận, top-10 `>= 1800` Thách Đấu) và `internal/transport/httpserver` (`POST /api/bots/get|save`).
- `go build ./cmd/bangbang-server` biên dịch sạch.
