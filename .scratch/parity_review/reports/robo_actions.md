# Parity Report: robo_actions

- **Python oracle**: `server/domain/actions/robo_actions.py`
- **Go target**: `server-go/internal/domain/arena/robo_npc.go`
- **Status**: `fixed` (ready for `verified` once `geometry/battle_map.go` external build break is resolved)

## Findings

| Severity | Finding | Resolution |
|---|---|---|
| High | `NewMayaChieftainBehavior` in `robo_npc.go:53` set `ShotDamage: pycompat.MustDecimal("301.6")` instead of `100`. In Python `MayaChieftain`, `301.6` is `iAttack` while `cast()` inherits `RoboActions.cast` which passes `D(100)` as `raw`. | Fixed `NewMayaChieftainBehavior` in `robo_npc.go:53` to `ShotDamage: pycompat.DecimalFromInt(100)`. |

## Function map

| Python symbol | Go symbol | Status | Notes |
|---|---|---|---|
| `RoboActions.__init__` | `NewRoboBehavior` | match | 1000006, 2250ms, energy, `D(100)` raw |
| `RoboActions.snapshot` | `(*RoboBehavior).OnSpawn` | match | Emits `S1556` `EncodeSpawnObject` |
| `RoboActions.commit_hp` | `(*TankActor).CommitHP` + `handleDeath` | match | Removes dead Robo from scene |
| `RoboActions.cast` + `_event('robo_shot')` | `(*RoboBehavior).Cast` | match | 3-shot burst (+0ms, +300ms, +600ms) with generation & block checks |
| `MayaChieftain.__init__` | `NewMayaChieftainBehavior` | fixed | 1000041, 4000ms, physical, `D(100)` raw |

## Cross-package callers/callees audit

- `NewRoboBehavior` and `NewMayaChieftainBehavior` are called from `modes/pk_runtime.go` and `arena/robo_npc_test.go`.
- `RoboBehavior.NextShot` is registered on `Arena.Deadlines` in `OnSpawn` and `RegisterDeadlines`.

## Known Python bugs ported faithfully

- `RoboActions.sync_speed` is a no-op; burst shots at +300ms and +600ms re-check `start != dest` and `blocked('attack', now)` at fire time.

## Python-oracle verification

- Audited `server/domain/actions/robo_actions.py` lines 1-133 against `server-go/internal/domain/arena/robo_npc.go`.

## Tests added / run

- `robo_npc_test.go` suite in `server-go/internal/domain/arena/`.
