# Parity Review: tank_thor

- **Python**: `server/domain/actions/thor_actions.py`
- **Go**: `server-go/internal/domain/tanks/thor.go`
- **Status**: `verified`

## Findings
1. **Slot 0, Readiness & Rejected Casts**: Added `HandlesSlot0Cast()`, `IsReady()`, and changed rejected casts in `Cast` from `return slot == 0` to `return false`.
2. **Charge Sync & Crystal CDR**: Added `syncECharge(self)` in `OnSpawn`/`Update`/`Cast`; switched charge regen (`-1`) and skill cooldowns (`slot`) to `self.SkillCooldown`.
3. **Stealth AoE Parity**: Switched `spawnField`, `HandleFlight` (`313301` impact), and `Cast` slot 10 (`thunder_strike`) to iterate `a.ActorsInOrder()` directly matching Python `self.arena.actors.values()`.

## Function map
| Python (`server/domain/actions/thor_actions.py`) | Go (`server-go/internal/domain/tanks/thor.go`) | Status |
|---|---|---|
| `ThorActions.on_spawn` / `update` / `interrupt` | `ThorBehavior.OnSpawn` / `Update` / `Interrupt` | Fixed & verified |
| `ThorActions._field` / `_event` (`thunder_field` / `strike`) | `ThorBehavior.spawnField` / `Cast` | Fixed & verified |
| `ThorActions._flight` | `ThorBehavior.HandleFlight` | Fixed & verified |
| `ThorActions.cast` | `ThorBehavior.Cast` | Fixed & verified |

## Cross-package callers/callees audit
- `arena.TankActor` (`HandlesSlot0Cast`, `IsReady`, `CooldownPacket`, `SkillCooldown`, `SetCooldown`, `Shoot`), `arena.Arena` (`ActorsInOrder`, `AddObject`, `RemoveObject`, `RegisterDeadline`), `protocol.MsgCBattleSkill`.

## Tests added / run
- Added `server-go/internal/domain/tanks/thor_parity_test.go`.
- `go test -race -count=1 -run "Test(Thor|ThuyTinh|GoldenDiffAll81M6Tanks)" ./internal/domain/tanks/...` -> PASS.
