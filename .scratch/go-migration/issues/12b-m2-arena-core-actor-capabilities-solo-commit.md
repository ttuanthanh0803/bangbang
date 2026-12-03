# 12b: M2 — Arena Core, TankActor/TankBehavior, Capabilities & Solo Match Commit

Status: done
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

## Hoàn thành (2026-11-22)
- `internal/protocol/messages.go`: bổ sung message IDs battle (`501/503/510`, `1553/1554/1556/1558/1559/1560/1564/1572/1581/1605`).
- `internal/domain/arena/`:
  - `packets.go`: encoder byte-exact cho `S1564` scene update, `S1554`, `S1558`, `S1559`, `S1560`, `S1572`, `S1605`, `S1556`, `S1553`, cùng decoders `C501`/`C510`/`C503`.
  - `behavior.go`: `TankBehavior` (~28 hooks), `BaseBehavior` embeddable, capability interfaces (`StasisProvider`, `WaterWallProvider`, `ProjectileAbsorber`, `BorrowedKitHost`, `StatLoanProvider`, `MapActorRect`).
  - `actor.go`: `TankActor`, `MotionState`, `BuffInstance`, `CooldownSlot`, movement/clipping, speed/fire interval, buff/shield/heal/damage pipeline, projectile `Shoot`/`FlightStep` (20ms ticks), respawn & `ShiftDeadlines`.
  - `arena.go`: `Arena` deterministic min-heap `(dueMS, seq)`, object ID `(type << 26) | serial`, `Actors` dùng `pycompat.OrderedMap`, `Step(nowMS)`/`HandleInput`/`ShiftAll`/`Snapshot` (`observable_state.schema.json`), và 1-goroutine/Arena runner với bounded `inputCh` + `defer recover()`.
  - `robo_npc.go`: `RoboBehavior` (`BaseBehavior` + `MapActorRect`) cho NPC/map obstacles.
  - `deadline.go`: hỗ trợ duyệt map có key unexported trong `ValidateNoUnregisteredTimeFields`.
  - `arena_test.go`: reflection test, packet wire parity, `ShiftAll`, 1v1 combat + shield/death/respawn, capabilities & Robo rect collision, và 20 arena song song dưới `-race` kèm panic isolation.
- `migrations/00003_match_results.sql` + `internal/store/postgres/queries/battle.sql` + `sqlcdb/battle.sql.go`: bảng `match_commits` (`match_id PRIMARY KEY`) + query atomic currency update.
- `internal/app/battle/`: `commit.go` (`CommitMatchResult` idempotent theo `match_id` + `ledger` trong 1 Postgres TX) và `manager.go` (`Manager` chạy `StartSoloMatch`, encode S-frames và commit sau trận), kèm `manager_test.go` (sequential + 5-goroutine duplicate `match_id` idempotency và solo match E2E trên Postgres thật).
- Xác minh: `cd server-go && make check && go build ./cmd/bangbang-server` -> `go vet` clean, `go test -race ./...` (tất cả package pass, `internal/domain/arena` + `internal/app/battle`), `golangci-lint run ./...` **0 issues**.
