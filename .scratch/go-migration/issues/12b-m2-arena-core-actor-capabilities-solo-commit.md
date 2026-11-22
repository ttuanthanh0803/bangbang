# 12b: M2 — Arena Core, TankActor/TankBehavior, Capabilities & Solo Match Commit

Status: ready-for-agent
Blocked by: 12a
Parent: 12
Spec: ../spec.md

## Mục tiêu
Xây dựng lõi vòng lặp trận đấu (1 goroutine / `Arena`), hệ thống `TankActor` + `TankBehavior` + `BaseBehavior` + capability interfaces (`spec.md` §5b), và luồng vào trận solo + commit kết trận idempotent theo `match_id` (ADR-0004).

## Phạm vi
- `internal/domain/arena/`: `Arena` (ticker 20ms, event heap xác định, `defer recover()`, input channel có giới hạn, `ShiftAll`, cooldown/charge/shield/buff engine), `TankActor`, `TankBehavior`, `BaseBehavior`, capability interfaces (`StasisProvider`, `WaterWallProvider`, `ProjectileAbsorber`, `BorrowedKitHost`, `StatLoan`), summon actors & `RoboActions` NPC/map actor nền.
- `internal/app/battle/`: quản lý vòng đời Arena solo, encoder packet battle S-frames, và commit kết trận idempotent theo `match_id` + `ledger` (ADR-0004).
- Test `go test -race` chạy 20 arena đồng thời.

## Tiêu chí nghiệm thu
- `Arena` pass `go test -race` với 20 arena đồng thời và `defer recover()` bảo vệ panic từng phòng.
- Reflection test quét `TankActor` + state không có raw time fields.
- Commit kết trận idempotent theo `match_id` pass trên Postgres thật.
- `make check` pass.
