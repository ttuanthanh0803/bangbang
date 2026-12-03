# Parity review: combat_geometry

- Python: `server/domain/battle/combat_geometry.py`
- Go: `server-go/internal/domain/geometry/geometry.go`
- Date: 2026-11-24
- Status: verified

## Findings

No logic discrepancies or bugs found. All spatial geometry primitives in `server/domain/battle/combat_geometry.py` have exact behavioral parity in `server-go/internal/domain/geometry/geometry.go` (and in `battle_map.go` / `arena/actor.go` where map-bound and actor-dispatch functions live).

## Function map

| Python (`combat_geometry.py`) | Go (`geometry.go` / `battle_map.go` / `actor.go`) | Status | Notes |
|---|---|---|---|
| `TANK_CONTACT_RADIUS = 36` | `geometry.TankContactRadius = 36.0` | Parity | Exact match |
| `TANK_MOVE_HALF = 36` | `geometry.TankMoveHalf = 36.0` | Parity | Exact match |
| `point_at(start, end, fraction)` | `geometry.PointAt(start, end, fraction)` | Parity | Exact linear interpolation |
| `circle_contact(start, end, cStart, cEnd, radius)` | `geometry.CircleContact(start, end, cStart, cEnd, radius)` | Parity | Identical quadratic solver, `c <= 0` early return, `a == 0 \|\| disc < 0` guard, `[0, 1]` bounds |
| `rect_contact(start, end, rectangles, padding)` | `geometry.RectContact(start, end, rects, padding)` | Parity | Identical slab clipping, division order, and `first == 0.0` early return |
| `actor_contact(start, end, actor, prev, now, radius)` | `arena.ActorContact(start, end, target, prevMS, nowMS, radius)` (`actor.go:3047`) | Parity | Checks `MapActorRect` (`pad = max(0, radius-36)`, `max(0, hit-1e-7)`), else `CircleContact` |
| `map101_walls()` / `map101_tank_bounds()` | `geometry.LoadMapData` / `map101TankBounds` (`battle_map.go`) | Parity | Generalized to `BattleMap` |
| `clamp_tank_position(pos)` | `(*BattleMap).ClampTankPosition(pos)` (`battle_map.go:685`) | Parity | Uses `pycompat.Round` (half-even) |
| `clip_tank_motion(start, dest)` | `(*BattleMap).ClipTankMotion(start, dest)` (`battle_map.go:731`) | Parity | Clips to `Bounds` and `PlayableExterior` |
| `clear_tank_landing(start, dest)` | `(*BattleMap).ClearTankLanding(start, dest, water)` (`battle_map.go:750`) | Parity | Uses `WalkBodyPadding` (35.999) and `TankMoveHalf` (36.0) |
| `wall_contact(start, end, padding)` | `(*BattleMap).WallContact(start, dest, padding, exclude, bullets)` (`battle_map.go:833`) | Parity | Accelerated by `RectIndex` (192px grid) |
| *(additional helpers)* | `Dist`, `DistanceToSegment`, `StripHitCircleDistance`, `StripHitCircle`, `InStrip`, `InCone`, `AimedPoint`, `Aimed`, `Angle`, `NormalizeAngle`, `AngleDiff`, `DegToRad`, `RadToDeg`, `RotatePoint`, `PointsWithinTolerance`, `Vector*`, `RectIndex` | Parity | Ported from `melee_common.py`, `bot_pro_hazards.py`, `geometry.cpp`, etc. |

## Cross-package callers/callees audit

- **Callers**: `geometry` is imported across `domain/arena`, `domain/tanks`, `domain/bots`, `domain/modes`, and `app/battle`. All exported primitives (`PointAt`, `Dist`, `RectContact`, `CircleContact`, `DistanceToSegment`, `StripHitCircle*`, `InStrip`, `InCone`, `Aimed*`, `RectIndex`, vector/angle helpers) are actively wired in production code and/or `BattleMap`.
- **Callees**: `geometry.go` depends only on stdlib `math` and `internal/pycompat` (`pycompat.Round` for Python half-to-even rounding in `Aimed`). No circular dependencies or dead code.

## Python-oracle verification

- **Layer 1 (Entry & Wire)**: N/A (pure domain math; `IntPoint` JSON tags `x`/`y` match wire structs).
- **Layer 2 (Contract & Dispatch)**: `ActorContact` in `arena/actor.go` preserves `hasattr(actor, 'map_rect')` dispatch via `MapActorRect` interface before falling back to `CircleContact`.
- **Layer 3 (State & Timing)**: Stateless pure functions; `Aimed` and `ClampTankPosition` use `pycompat.Round` for Python banker's rounding; `CircleContact` and `RectContact` preserve exact floating-point operation order and `t` bounds.
- **Layer 4 (Outbound & Wiring)**: `RectIndex` 192px broad-phase acceleration is wired into `BattleMap` (`bulletIndex`, `moveIndex`, `walkTerrainIndex`, `walkObjectIndex`) and produces identical results to linear `RectContact`.

## Tests added / run

- Ran `cd server-go && go test -count=1 ./internal/domain/geometry/...`:
  - `TestGeometryGoldenVectors` — PASS (validates `RectContact`, `CircleContact`, and `BattleMap` walk/wall/bounds/clip/clear probes against `testdata/golden/geometry_vectors.json`)
  - `TestDistanceToSegment` — PASS
  - `TestStripHitCircle` — PASS
  - `TestInStripAndInCone` — PASS
  - `TestAimedAndVectorMath` — PASS
  - `TestBattleMapPortalsAndBounds` — PASS
  - `TestCombatGeometryPythonOracle` — PASS (verifies diagonal strip/cone and banker's rounding in `Aimed`)

