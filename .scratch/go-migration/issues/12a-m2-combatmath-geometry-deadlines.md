# 12a: M2 — CombatMath, Geometry, Deadlines & 91 Playable Tanks List

Status: done
Blocked by: 05, 07, 11
Parent: 12
Spec: ../spec.md

## Mục tiêu
Xây dựng các nền tảng domain thuần Go cho M2:
1. Danh sách chính thức **91 tank playable** sinh tự động từ `server/domain/actions/registry.py` (`internal/domain/tanks/playable_gen.go`).
2. `internal/domain/combatmath/`: port 100% `combat_math.py` (`prec=60`, `ROUND_HALF_UP`, scratch `pycompat.DecimalContext` tái sử dụng per-Arena), bit-exact với vector Python Oracle.
3. `internal/domain/geometry/`: port 100% `geometry.cpp`, `combat_geometry.py`, `battle_map.py` (`RectIndex` 192px + linear fallback, `CanWalkTo`, `CanWalkStep`, `ClipTankMotion`, `ClearTankLanding`, `RecoverWalkPosition`, `WalkEnd`), khớp với vector Python Oracle trên Map 101, Map 7 và Map 19.
4. `internal/domain/arena/deadline.go`: kiểu `Deadline`, `DeadlineRegistry` (`ShiftAll(deltaMS)`), và hàm kiểm tra phản chiếu `ValidateNoUnregisteredTimeFields` phát hiện mọi field thời gian thô (`time.Time`, `*MS`, `*At`, `*Expires`, ...) không đăng ký (spec §5).

## Tiêu chí nghiệm thu
- `python3 server-go/scripts/gen_playable_tanks.py` sinh đúng 91 tank từ `registry.py` (không tính `robo_actions.py` / `economy_actions.py`).
- `combatmath` khớp bit-exact 100% vector từ Python Oracle (`combatmath_vectors.json`).
- `geometry` khớp 100% vector từ Python Oracle (`geometry_vectors.json`) trên Map 101, Map 7, Map 19.
- Reflection checker phát hiện field thời gian chưa đăng ký.
- `cd server-go && make check` pass (0 issues) và có benchmark cho `combatmath` & `geometry`.

## Comments
- 2026-11-22 (Done): Đã hoàn thành toàn bộ nền tảng M2 (`12a`):
  - `server-go/scripts/gen_playable_tanks.py` → sinh [playable_gen.go](../../../server-go/internal/domain/tanks/playable_gen.go) với đúng 91 tank playable từ `registry.py` (+ `playable_test.go`).
  - `server-go/internal/domain/combatmath/{combatmath.go,combatmath_test.go}`: port 100% `combat_math.py` (`prec=60`, `ROUND_HALF_UP`), đối chiếu bit-exact 100% với `tools/golden_capture/gen_combatmath_vectors.py` → `server-go/testdata/golden/combatmath_vectors.json`.
  - `server-go/internal/domain/geometry/{geometry.go,battle_map.go,geometry_test.go}`: port `geometry.cpp`, `combat_geometry.py`, `battle_map.py`, đối chiếu khớp 100% với `tools/golden_capture/gen_geometry_vectors.py` → `server-go/testdata/golden/geometry_vectors.json` trên Map 101, Map 7 và Map 19.
  - `server-go/internal/domain/arena/{deadline.go,deadline_test.go}`: `Deadline`, `DeadlineRegistry.ShiftAll`, và `ValidateNoUnregisteredTimeFields` (reflection guard phát hiện raw `time.Time`/integer timestamp chưa đăng ký).
  - Verified (`cd server-go && make check`): `go vet`, `go test -race ./...`, `golangci-lint run ./...` (`0 issues`).
  - Benchmarks (`Intel Xeon W-1370P @ 3.60GHz`): `BenchmarkDamageAmount` `3786 ns/op` (`26 allocs`), `BenchmarkApplyDamage` `2077 ns/op` (`19 allocs`), `BenchmarkRectIndexContactMap19` `1566 ns/op` (**`0 B/op`, `0 allocs`**), `BenchmarkCanWalkStepMap19` `165.3 ns/op` (**`0 B/op`, `0 allocs`**).
