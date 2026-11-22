# 13b: M3 — Rooms, Prebattle Selection, Matchmaking & Loading Barrier

Status: done
Blocked by: 13a
Parent: 13
Spec: ../spec.md

## Mục tiêu
Port vòng đời phòng chờ, chọn tank trước trận (`prebattle_selection.py`), ghép trận thường/Ranked, và đồng bộ loading barrier giữa nhiều tài khoản trước khi vào `Arena`.

## Phạm vi
- Room state machine trong `internal/app/rooms` (tạo phòng, vào/ra phòng, sẵn sàng, đổi phe, roster bot dùng `bots.EffectiveRoomSetup` theo scope phòng).
- Prebattle tank selection (`prebattle_selection`) & loading barrier timeout/all-ready trước khi khởi tạo trận.
- Hàng đợi matchmaking casual và Ranked (bao gồm giữ bất biến ELO-based PRO V3 cho Ranked).
- Codec Sixcube cho gói phòng & prebattle/matchmaking trong `internal/protocol` / `internal/app/rooms`.

## Tiêu chí nghiệm thu
- Test 2 tài khoản thật qua WS cùng vào một phòng, chọn tank, qua loading barrier và bắt đầu trận đồng thời.
- `make check` pass.

## Kết quả nghiệm thu
- Wire codec phòng/prebattle/matchmaking Sixcube (`internal/protocol/rooms.go`, `messages.go`) và guard `<H + JSON` cho `C60006` (`internal/transport/wsbridge/guard.go`) hoàn chỉnh, pass unit test wire layout & validation.
- State machine `internal/app/rooms` (room lifecycle, 64-entry `request_id` SHA-256 idempotency cache, `C215` prebattle selection giữ nguyên primary tank UUID, hàng chờ Ranked FIFO / fallback 5s & bất biến ELO PRO V3, loading barrier all-ready / 20s timeout, Sweep & grace periods) pass `-race`.
- Test E2E qua WebSocket thật + Postgres thật (`internal/app/lobby/rooms_integration_test.go`): 2 tài khoản thật tạo phòng `C60006`, duyệt sảnh `C607`, vào phòng, sẵn sàng `C602`, chọn tank `C215`, khóa `C614` -> `S1705`, đồng bộ loading barrier `C605`/`C552` và bắt đầu trận đồng thời (`S1709` + `S1564`), cùng ghép trận Ranked 2 người qua `C60006 rank_queue`.
- `make check` (`go vet ./...`, `go test -race ./...`, `golangci-lint run ./...` = `0 issues`) và `go build ./cmd/bangbang-server` pass hoàn toàn.
