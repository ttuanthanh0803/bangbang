# 13c: M3 — Multiplayer Battle Coordinator & 120s Reconnect Registry

Status: done
Blocked by: 13b
Parent: 13
Spec: ../spec.md

## Mục tiêu
Chạy trận PvP nhiều người chơi trên shared `Arena` (tối đa 1 trận hoạt động mỗi `profileID`) và hỗ trợ reconnect 120s cho cả solo lẫn multiplayer theo ADR-0004.

## Phạm vi
- Registry `profileID -> active match` in-memory (khóa tối đa 1 trận/profile, không dùng `reserved_runs` SQL).
- Hỗ trợ disconnect tạm thời & timer reconnect **120 giây** cho cả solo và multiplayer:
  - Dưới 120s: gắn lại socket vào `Arena` đang chạy, đẩy snapshot đầy đủ (trạng thái phòng, actor, HP/shield/buff/cooldown/object, scoreboard `pk_rules`) và tiếp tục trận liền mạch.
  - Quá 120s (hoặc thoát chủ động): xử lý forfeit/rời trận theo quy tắc cũ và kết toán transaction nếu kết trận.
- Dây nối `SettleSharedMatch` từ `13a` khi `Arena` kết thúc trận nhiều người chơi.

## Tiêu chí nghiệm thu
- Test ngắt kết nối <120s vào lại tiếp tục trận thành công (cả solo và 2 người chơi).
- Test ngắt kết nối >120s xử lý đúng forfeit/kết toán theo quy tắc cũ.
- `make check` pass với `-race`.

## Kết quả nghiệm thu
- Bổ sung điều khiển goroutine-safe trên `Arena` (`Do`, `SetPaused`/`ShiftAll` không lệch deadline, `IsPaused`, `ForceFinish` hỗ trợ `Abandoned`) và `modes.BuildEntrySnapshot` (`S1586`, `S1550`, `S1551`, active `S1558`/`S1572`, `S1710`/`S1561` hoặc `S1708`) kèm unit test [entry_snapshot_test.go](file:///opt/project/BangBang_Offline/server-go/internal/domain/modes/entry_snapshot_test.go).
- Triển khai registry `profileID -> matchID` (tối đa 1 trận/profile), `StartSharedMatch`, `DisconnectPlayer`, `ReconnectPlayer`, `LeaveMatch`, `SweepDisconnects` (`120s` grace), và dây nối `SettleSharedMatch` (`13a`) trong `internal/app/battle/manager.go` & `shared.go`, pass real-Postgres + `-race` trong [shared_test.go](file:///opt/project/BangBang_Offline/server-go/internal/app/battle/shared_test.go) (solo reconnect/abandon, 2 người chơi reconnect `<120s`, forfeit `>120s` + kết toán ELO, và cả hai mất kết nối `>120s` bỏ trận không phạt).
- Dây nối vào `lobby` & `bootstrap` và xác nhận qua WS thật + Postgres thật trong [reconnect_integration_test.go](file:///opt/project/BangBang_Offline/server-go/internal/app/lobby/reconnect_integration_test.go).
- `make check` (`go vet ./...`, `go test -race ./...`, `golangci-lint run ./...` = `0 issues`) và `go build ./cmd/bangbang-server` pass hoàn toàn.
