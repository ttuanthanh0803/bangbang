# Parity review: battle_map

- Python: `server/domain/battle/battle_map.py`, `server/domain/battle/map_portals.py`
- Go: `server-go/internal/domain/geometry/battle_map.go` (portal runtime in `server-go/internal/domain/modes/map_modes.go`)
- Guideline: `docs/agents/parity-bug-hunting.md`
- Date: 2026-11-24
- Recommended Status: `verified`

## Findings

| # | Severity | Area | Python behaviour | Go behaviour | Fix |
|---|---|---|---|---|---|
| 1 | Info | Map 7 playable exterior (`battle_map.py:87`) | Adds `((0, 0, width, 216), (0, 0, 216, 504))` to `_playable_exterior` for Map 7 movement/landing without affecting bullet sightlines. | `LoadMapData` (`battle_map.go:192-197`) sets `PlayableExterior` identically for `mapID == 7`. | None required; matches oracle. |
| 2 | Info | Dynamic obstacle removal (`battle_map.py:117-132`) | `remove_objects` subtracts `Counter(rectangles)` from `data['walls']`, `data['movement_walls']`, and `_walk_objects`, preserving `walkTerrainIndex` and rebuilding spatial bins. | `BattleMap.RemoveObjects` (`battle_map.go:297-308`) subtracts `countRects(rectangles)` from immutable `Data` slices and rebuilds `bulletIndex`, `moveIndex`, `walkObjectIndex`, and clears `walkCache`. | None required; matches oracle. |
| 3 | Info | Portal data & runtime (`map_portals.py`) | `BattleMap` loads portal definitions; runtime portal ticking (`install`, `tick`, `snapshot`) lives in `map_portals.py`. | `LoadMapData` parses `MapPortal` entries (Map 35, Map 40); runtime `InstallPortals`, `TickPortals`, and `PortalsSnapshotPacket` (`S1589`) are implemented in `server-go/internal/domain/modes/map_modes.go`. | None required; matches oracle. |

## Function map

| Python | Go | Status | Notes |
|---|---|---|---|
| `battle_map._definition` / `BattleMap.__init__` | `LoadMapData` / `NewBattleMap` / `LoadBattleMap` (`battle_map.go:116-294`) | match | Supports map 101, 40002, and all `battle_map_*` JSONs + NPC/barrier walk rects. |
| `BattleMap.remove_objects` | `BattleMap.RemoveObjects` (`battle_map.go:297-308`) | match | Multiset subtraction from `Data` preserving overlapping terrain. |
| `BattleMap.spawn` / `inside` | `BattleMap.Spawn` / `Inside` / `InsideInt` (`battle_map.go:311-328`) | match | Camp spawn/respawn modulo indexing and canvas bounds check. |
| `BattleMap.clamp_tank_position` | `BattleMap.ClampTankPosition` / `ClampTankPositionInt` (`battle_map.go:336-348`) | match | Uses `pycompat.Round` (banker's rounding). |
| `BattleMap.in_playable_region` / `_clip_playable_motion` / `clip_tank_motion` | `InPlayableRegion` / `clipPlayableMotion` / `ClipTankMotion` (`battle_map.go:361-398`) | match | Clips ray against bounds and `PlayableExterior` with `roundTowardOrigin`. |
| `BattleMap.clear_tank_landing` / `_mobile_tank_landing` | `ClearTankLanding` / `mobileTankLanding` (`battle_map.go:401-481`) | match | Backtracks along ray on wall overlap and exits 72px dead-end pockets. |
| `BattleMap.wall_contact` | `BattleMap.WallContact` (`battle_map.go:484-489`) | match | Uses `bulletIndex` for `bullets || padding == 0`, else `moveIndex`. |
| `BattleMap.can_walk_to` / `can_walk_step` | `CanWalkTo` / `CanWalkStep` (`battle_map.go:520-586`) | match | 9-cell 24px grid + continuous 72px body clearance + interval cut validation. |
| `BattleMap.recover_walk_position` / `walk_end` | `RecoverWalkPosition` / `WalkEnd` (`battle_map.go:589-722`) | match | Minimal boundary exit with deterministic `(dist, x, y)` tie-breaker; 24px step probe. |
| `map_portals.*` | `MapPortal` (`battle_map.go:26-34`) + `modes/map_modes.go:1586-1710` | match | Portal definitions parsed in `battle_map.go`; runtime tick/S1589 in `modes/map_modes.go`. |

## Cross-package callers/callees audit

- **Callers & production wiring**:
  - `geometry.LoadBattleMap` is called by `app/battle` when constructing `arena.Arena`, and `BattleMap` methods (`WallContact`, `CanWalkTo`, `CanWalkStep`, `WalkEnd`, `ClearTankLanding`, `ClipTankMotion`, `RecoverWalkPosition`, `ClampTankPosition`, `RemoveObjects`) are called by `arena/actor.go`, `arena/robo_npc.go`, `bots/`, and `tanks/`.
- **Arithmetic & sorting**:
  - No `sort.Slice` or `math.Round` in `battle_map.go`; all discrete rounding uses `pycompat.Round`, and `cuts`/`xs`/`ys` use `slices.Sort`.
- **Concurrency**:
  - `MapData` is immutable after load; `BattleMap` (including `walkCache`) is owned by a single `Arena` simulation goroutine. Verified with `go test -race`.

## Known Python bugs ported faithfully

- `Map 7` north/west exterior void (`((0, 0, width, 216), (0, 0, 216, 504))`) is blocked only for movement/landing, not for bullets or sightlines.
- `RecoverWalkPosition` uses `(dist, x, y)` tie-breaking (`min(legal, key=lambda p: (math.dist(pos, p), p))`).

## Python-oracle verification

- `TestGeometryGoldenVectors` (`geometry_test.go:77-182`) verifies `CanWalkTo`, `CanWalkStep`, `WalkEnd`, `ClampTankPosition`, `ClipTankMotion`, `ClearTankLanding`, `RecoverWalkPosition`, and `WallContact` against Python-generated `testdata/golden/geometry_vectors.json`.
- `TestBattleMapPortalsAndBounds` verifies Map 35 & Map 40 portals, Map 1 air drops, and Map 402 PVE barriers against real gamedata.

## Tests added / run

- Verified in `server-go/internal/domain/geometry/geometry_test.go`:
  - `TestGeometryGoldenVectors`, `TestBattleMapPortalsAndBounds`.
- Command run: `cd server-go && go test -race -count=1 ./internal/domain/geometry/...` -> PASS.
