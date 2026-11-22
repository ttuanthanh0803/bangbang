# 12d: M2 — 10 Tank Mẫu Batch 2 (Pumpkin, ThuyTinh, Aquaman, Noel, Kakashi) & Arena Benchmark

Status: done
Blocked by: 12c
Parent: 12
Spec: ../spec.md

## Mục tiêu
Port 5 tank mẫu còn lại (phủ đầy đủ các capability: Summon/HuluTurret, WaterWall, ProjectileAbsorb/BorrowedKits, CC/Stasis) và benchmark 250 phòng 4v4:
- `10000052` Pumpkin (+ PumpkinGhost / HuluTurret summon)
- `10000079` ThuyTinh (WaterWallProvider)
- `10000110` Aquaman
- `10000054` Noel
- `10000055` Kakashi (BorrowedKitHost)

## Tiêu chí nghiệm thu
- Diff test pass toàn bộ 13 golden combat traces M0 (`sample_1v1_*` + 10 tank mẫu).
- Reflection test pass toàn bộ 10 tank.
- Benchmark 250 arena chạy song song đạt **p99 tick < 5ms** và chứng minh headroom cho mục tiêu 2,000 CCU.
- `make check` pass.

## Kết quả triển khai & kiểm chứng
- Tinh chỉnh lõi `arena`/`actor` ([arena.go](file:///opt/project/BangBang_Offline/server-go/internal/domain/arena/arena.go), [actor.go](file:///opt/project/BangBang_Offline/server-go/internal/domain/arena/actor.go), [behavior.go](file:///opt/project/BangBang_Offline/server-go/internal/domain/arena/behavior.go)):
  - Thêm `ObjectTypeWaterWall = 3`, `AddObjectWithType`, `FreePositionWithExtra`, `StasisHoldProvider`, `BorrowableBehavior`, `OnDamageDealt`, `CheckAbsorbed`, `Cleanse`, `FreezeCooldowns`, `MP`/`MaxMP`/`AddMP`, `NoelBoxID`.
  - Fix dispatch `OnBasicDamage`/`OnSkillDamage` lên mục tiêu bị đánh (`target`), hỗ trợ cooldown rỗng cho summon trong `Snapshot`, flush packet trước `onFinish` trong `finishMatch`, và cache metadata `BuffTemplate_table.xml` trên `BuffInstance` để bỏ allocation hot path.
- Port 5 tank mẫu Batch 2 trong `server-go/internal/domain/tanks/`:
  - [pumpkin.go](file:///opt/project/BangBang_Offline/server-go/internal/domain/tanks/pumpkin.go) (`10000052` + `PumpkinGhostBehavior` `20001`)
  - [thuytinh.go](file:///opt/project/BangBang_Offline/server-go/internal/domain/tanks/thuytinh.go) (`10000079` + `WaterWallProvider`)
  - [aquaman.go](file:///opt/project/BangBang_Offline/server-go/internal/domain/tanks/aquaman.go) (`10000110` + `ProjectileAbsorber`)
  - [noel.go](file:///opt/project/BangBang_Offline/server-go/internal/domain/tanks/noel.go) (`10000054` + `NoelBoxBehavior` `StasisProvider` / `StasisHoldProvider`)
  - [kakashi.go](file:///opt/project/BangBang_Offline/server-go/internal/domain/tanks/kakashi.go) (`10000055` + `BorrowedKitHost` + `KakashiWoodBehavior` `20003`)
- `TestGoldenDiffAllM2Scenarios`: pass **13/13** golden trace M0 bit-exact (`0.61s`).
- `TestReflectionAllM2TankStates`: pass toàn bộ **10/10 tank mẫu** + 3 summon behavior (`PumpkinGhost`, `NoelBox`, `KakashiWood`).
- `TestBenchmark250Arenas4v4` ([bench_250_test.go](file:///opt/project/BangBang_Offline/server-go/internal/domain/tanks/bench_250_test.go)) — 250 arena 4v4 đồng thời (2,000 actor, 100 tick @ 20ms trên Map 101):
  - `wall = 2.021s`, `sumTickCPU = 2.447s` (~1.21 core tương đương ~15% trên 8 vCPU)
  - **`p50 = 79.273µs`**, **`p95 = 206.619µs`**, **`p99 = 304.508µs`** (`0.305ms` << ngưỡng `5ms`), `max = 1.613ms`.
- `make check` (`go vet`, `go test -race ./...`, `golangci-lint` `0 issues`) và `go build ./cmd/bangbang-server` pass hoàn toàn.
