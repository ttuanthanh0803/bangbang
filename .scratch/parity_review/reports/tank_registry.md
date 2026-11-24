# Parity review: tank_registry

- Python: `server/domain/actions/registry.py`
- Go: `server-go/internal/domain/tanks/factory.go`
- Date: 2026-11-24
- Status: verified

## Findings

No parity discrepancies or logic bugs found.

- `server-go/internal/domain/tanks/factory.go` (`NewBehavior`) maps all 91 tank IDs from `server/domain/actions/registry.py` (`_TANK_ACTION_SPECS`) to their exact matching concrete `arena.TankBehavior` constructors (`checked: 91, mismatches: []`), with `&arena.BaseBehavior{}` fallback for unknown/NPC tank IDs (matching Python's `TankActions` fallback).
- `server-go/internal/domain/tanks/playable_gen.go` (`PlayableTanks`, `IsPlayableTank`, `LookupPlayableTank`) contains the exact same 91 sorted tank IDs, module names, and class names as `_TANK_ACTION_SPECS`.
- Shared kit helpers in `factory.go` (`rowInt`, `rowInt64`, `rowDec`, `roundPoint`, `intPoint`, `piercingStep`, `emitCooldownSlot`, etc.) use `pycompat.Round` / `pycompat.ParseDecimal` / deterministic `(frac, target.ID)` contact ordering.

## Function map

| Python (`server/domain/actions/registry.py`) | Go (`server-go/internal/domain/tanks/factory.go`, `playable_gen.go`) | Notes |
| --- | --- | --- |
| `_TANK_ACTION_SPECS` (91 entries) | `NewBehavior(tankID int, cat *gamedata.Catalog) arena.TankBehavior` | 91/91 tank IDs and behavior constructors match 1-to-1; default returns `&arena.BaseBehavior{}` |
| `tank_action_classes()` | `PlayableTanks`, `IsPlayableTank(tankID int) bool`, `LookupPlayableTank(tankID int) (PlayableTankSpec, bool)` | Generated from `_TANK_ACTION_SPECS`; 91 entries sorted ascending |
| — (Go shared tank helpers) | `skillRow`, `effectRow`, `buffRow`, `rowInt`, `rowInt64`, `rowDec`, `decMul*`, `decAdd`, `decSub`, `roundPoint`, `intPoint`, `ptFromInt`, `skillCooldown`, `emitCooldownSlot`, `stripHitCircleDistance`, `aimedPoint`, `inCone`, `piercingStep` | Shared helpers used across `internal/domain/tanks` |

## Cross-package callers/callees audit

- **Python callers**: `server/domain/battle/battle_runtime.py` (`BattleArena.__init__`), `server/domain/battle/kakashi_borrowing.py`, `server/domain/battle/borrowed_e.py` call `tank_action_classes()`.
- **Go callers**:
  - `server-go/internal/app/battle/shared.go` calls `tanks.NewBehavior(tankID, m.catalog)` for both human and bot actors.
  - `server-go/internal/app/lobby/handler.go`, `server-go/internal/app/economy/mail.go`, and `server-go/internal/app/economy/admin.go` iterate `tanks.PlayableTanks`.
  - No dead code or missing wiring.

## Python-oracle verification

- Cross-checked `_TANK_ACTION_SPECS` in `server/domain/actions/registry.py` against `factory.go` `case` labels and `playable_gen.go` `PlayableTanks`: `py count: 91`, `go factory count: 91`, `go gen count: 91`, `py == go_factory: True`, `py == go_gen: True`, `mismatches: []`.

## Tests added / run

- `cd server-go && go test ./internal/domain/tanks -run TestAll91PlayableTanksRegisteredAndDeadlineSafe -v` — **PASS** (11.58s): verifies all 91 playable tanks instantiate non-base concrete behaviors, pass `ValidateNoUnregisteredTimeFields` before and after attack/skills, and step cleanly.
- `cd server-go && go test ./internal/domain/tanks -run TestPlayableTanksCountAndM2Coverage -v` — **PASS** (0.00s): verifies 91 sorted entries, `IsPlayableTank` true for all 91 and false for `99999999`.
