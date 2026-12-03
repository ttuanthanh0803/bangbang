# Parity review: bot_navigation

- Python: `server/domain/bots/bot_ai.py` (`Navigation`), `server/domain/bots/bot_obstacles.py`, `server/domain/bots/bot_pro_navigation.py`, `server/domain/bots/bot_pro_hazards.py`
- Go: `server-go/internal/domain/bots/navigation.go`, `server-go/internal/domain/bots/obstacles.go`, `server-go/internal/domain/bots/pro_navigation.go`, `server-go/internal/domain/bots/hazards.go`
- Guideline: `docs/agents/parity-bug-hunting.md` (§3.4 Bot AI & Navigation)
- Date: 2026-11-24
- Recommended Status: `verified`

## Findings

| # | Severity | Area | Python behaviour | Go behaviour | Fix / Status |
|---|---|---|---|---|---|
| 1 | Low | `sort.Slice` stability in `hazards.go`, `obstacles.go`, `pro_navigation.go` | Python `sort()` / `sorted()` is Timsort (stable). | All `sort.Slice` calls replaced with `sort.SliceStable`. | Verified clean (`grep -rn "sort\.Slice("` returns 0 matches). |
| 2 | Low | `navigation.go` `24k+12` lattice & Octile A* | `bot_ai.py:Navigation` uses `24px` lattice centered at `24*k+12`, Octile distance heuristic, and `remove_obstacles` reset. | `Snap`, `octileEstimate`, `Navigation.Path`, `Navigation.RemoveObstacles` match `24k+12` lattice and Octile heuristic. | Verified. |
| 3 | Low | `hazards.go` hazard memory persistence | `bot_pro_hazards.py:observe` reuses initial `observed_at` for stationary hazards (`dist <= 24px`) until `> 1000ms` so bots do not endlessly re-delay reaction. | `ObserveHazardsWithPrior` (`hazards.go:52-113`) retains prior `ObservedAt` for stationary hazards within `24px` and `MatureHazards` gates on `age >= 180ms && age <= 1000ms`. | Verified via `TestNavigationObstaclesHazardsAndEngagementParity`. |

## Function map

| Python | Go | Status | Notes |
|---|---|---|---|
| `bot_ai.Navigation` (`neighbors`, `remove_obstacles`, `reachable`, `_clear`, `nearest`, `path`) | `NewNavigation`, `RemoveObstacles`, `Snap`, `CanWalk`, `Neighbors`, `Nearest`, `reachable`, `SameComponent`, `Clear`, `Path`, `gridPath` | match | `24k+12` lattice (`GridStep=24`), 8-direction corner-cut check, connected-component cache, Octile A*, hard ally avoidance + 360px danger penalty. |
| `bot_obstacles._without` / `note_blockage` / `selected` | `probeMapWithout`, `NoteBlockage`, `SelectedBlocker` | match | Probes map without barrier rects (`TurretRect`), queues `Brain.RouteBlocker` when path is blocked by destructible obstacle. |
| `bot_pro_navigation._ally_blocked` / `_walk_step` / `_native_escape` / `_native_route` / `path` | `AllyBlocked`, `AllyBlockedEdge`, `WalkStep`, `NativeEscape`, `proNativeEscape`, `proWalkStep`, `proNativeRoute`, `ProPathPoints`, `ProPath` | match | Native-step simulation (`ClipTankMotion` / water walls), 8-way escape, A* route with ally-edge avoidance. |
| `bot_pro_hazards.observe` / `mature` / `_segment_distance` / `_risk` / `_crosses` / `evade` | `ObserveHazards`, `ObserveHazardsWithPrior`, `MatureHazards`, `segmentDist`, `hazardRisk`, `hazardsCrossed`, `EvadeHazards`, `ProjectileRisk` | match | 600px sensor radius, 240px lookahead, LOS/wall check, 180ms reaction delay (`MatureHazards`), 8-way hazard/projectile evasion. |

## Cross-package callers/callees audit

- **Callers**:
  - `Controller.Tick` (`controller.go:272`) calls `ObserveHazardsWithPrior`.
  - `Controller.legacyDecide` (`controller.go:621`) and `Controller.eliteDecide` (`controller.go:714`) call `SelectedBlocker`.
  - `Controller.legacyEvade` (`controller.go:920, 940`) calls `ProjectileRisk`; `Controller.eliteEvade` (`controller.go:970`) calls `EvadeHazards`.
  - `Controller.walk` (`controller.go:1013-1033`) calls `ProPath`, `c.nav.Path`, `WalkStep`, `NoteBlockage`, `NativeEscape`, `AllyBlockedEdge`.
  - `arena.BattleMap.RemoveObstacles` invalidates `Controller.nav` via `RemoveObstacles()`.
- **Deadlines & `ShiftAll` safety**:
  - `HazardSample.ObservedAt` values in `Brain.Hazards` are shifted in `Controller.syncDeadlineShift()` (`controller.go:222-224`) via `Deadline.Shift`.
- **Determinism**:
  - `pycompat.Round` used for all grid snaps (`Snap`, `EvadeHazards`, `ProPath`, `proNativeRoute`); all sorts use `sort.SliceStable`.

## Known Python bugs ported faithfully

- `bot_pro_hazards.py:observe` preserves the first `observed_at` timestamp for stationary hazards (`<= 24px` drift), which means a hazard that remains stationary past `1000ms` ages out of `MatureHazards` until re-observed or moved. `ObserveHazardsWithPrior` + `MatureHazards` preserve this exact lifecycle.
- `bot_ai.py:Navigation.snap` centers cells at `24*k + 12` (`round((x-12)/24)*24 + 12`) rather than `24*k`; `Snap` preserves this exact offset.

## Python-oracle verification

- Verified `TestNavigationObstaclesHazardsAndEngagementParity` (`parity_audit_test.go:252-322`):
  - Destructible crate obstacle (`Barrier=true`, `TurretRect`) observed, queued via `NoteBlockage` into `br.RouteBlocker`, and returned by `SelectedBlocker`.
  - Stationary hazard `388311` retains initial `ObservedAt` across `ObserveHazardsWithPrior` at `t0 + 200ms`.
- Verified `TestController4v4LegacyVsEliteM2` and `TestBotAndPKGoldenDiff` (full match navigation, pathing, and evasion).

## Tests added / run

- Ran `cd server-go && go build ./...` and `cd server-go && go test -v -race ./internal/domain/bots/...` — all 10 tests pass with `-race`.
