# 12c: M2 — 10 Tank Mẫu Batch 1 (IronMan, Gundam, QuanVu, Panther, Assassin)

Status: done
Blocked by: 12b
Parent: 12
Spec: ../spec.md

## Mục tiêu
Port 5 tank mẫu đầu tiên theo kiến trúc `TankBehavior` + `BaseBehavior` + registered `Deadline`s và đối chiếu Observable State bit-exact/tier parity với golden traces từ M0:
- `10000001` IronMan
- `10000019` Gundam
- `10000056` QuanVu
- `10000100` Panther
- `10000048` Assassin

## Tiêu chí nghiệm thu
- Diff test so sánh `ironman_10000001.trace.json`, `gundam_10000019.trace.json`, `quanvu_10000056.trace.json`, `panther_10000100.trace.json`, `assassin_10000048.trace.json` pass đúng parity contract (§4).
- Reflection test `ValidateNoUnregisteredTimeFields` pass cho toàn bộ 5 tank state struct.
- `make check` pass.

## Hoàn thành (2026-11-22)
- `internal/pycompat/mt19937.go` + `mt19937_test.go`: `PythonRandom` khớp chính xác CPython MT19937 (`random.Random(seed)` + override queue cho diff test).
- `internal/protocol/messages.go` + `internal/domain/arena/{packets,behavior,arena,actor}.go`: bổ sung message IDs `514/1562/1579/1583/1603`, `RNG` interface, `Step` truyền `dueMS` cho event heap, `AddObject`/`RemoveObject`/`TeamVisible`, XML `BuffTemplate` `201` attr/speed/fire-interval/decay aggregation, buff `50353` speed lock, `AddBuffShield`, `PrepareDisplacement`, `LaunchDash` + `HandleFlight`.
- `internal/domain/tanks/`:
  - `factory.go`: `NewBehavior(tankID, catalog)` + shared XML/math helpers.
  - `ironman.go` (`10000001`), `gundam.go` (`10000019`), `quanvu.go` (`10000056`), `panther.go` (`10000100`), `assassin.go` (`10000048`).
  - `golden_diff_test.go`: Observable State diff harness pass **8/8 golden traces** (`sample_1v1_basic`, `sample_1v1_buff`, `sample_1v1_skill`, `ironman_10000001`, `gundam_10000019`, `quanvu_10000056`, `panther_10000100`, `assassin_10000048`) bit-exact HP/shield/buff/cooldown và ±1px position, cộng `TestReflectionBatch1TankStates` pass 5/5 tank.
