# Parity Review: tank_stonegod

- **Python**: `server/domain/actions/stonegod_actions.py`
- **Go**: `server-go/internal/domain/tanks/stonegod.go`
- **Status**: `verified`

## Findings
1. **Slot 0 & Readiness**: Added `HandlesSlot0Cast() bool { return true }` and `IsReady() bool { return t.ready != nil }`.
2. **Crystal CDR**: Switched `endStorm` (slot 10, `6000ms`), `endBurrow` (slot 1, `8000ms`), and `Cast` slot 2 (`30000ms`) from `skillCooldown(a, ...)` to `self.SkillCooldown(a, ..., slot)` so crystal CDR applies matching Python `self.skill_cooldown(..., slot)`.

## Function map
| Python (`server/domain/actions/stonegod_actions.py`) | Go (`server-go/internal/domain/tanks/stonegod.go`) | Status |
|---|---|---|
| `StoneGodActions.on_spawn` | `StoneGodBehavior.OnSpawn` | Parity verified |
| `StoneGodActions._end_storm` / `_end_burrow` | `StoneGodBehavior.endStorm` / `endBurrow` | Fixed & verified |
| `StoneGodActions._end_attach` | `StoneGodBehavior.endAttach` | Parity verified |
| `StoneGodActions.interrupt` / `on_control` | `StoneGodBehavior.Interrupt` / `OnControl` | Parity verified |
| `StoneGodActions._flight` | `StoneGodBehavior.HandleFlight` | Parity verified |
| `StoneGodActions._emerge` / `_event` / `cast` | `StoneGodBehavior.emerge` / `stepStorm` / `stepDash` / `Cast` | Fixed & verified |

## Cross-package callers/callees audit
- `arena.TankActor` (`HandlesSlot0Cast`, `IsReady`, `CooldownPacket`, `SkillCooldown`, `SetCooldown`, `BlinkDestination`, `SetMotion`, `Shoot`), `arena.Arena` (`ActorsInOrder`, `AddObject`, `RemoveObject`, `RegisterDeadline`), `protocol.MsgCBattleSkill`.

## Tests added / run
- Added `server-go/internal/domain/tanks/stonegod_parity_test.go`.
- `go test -race -count=1 -run "Test(StoneGod|Strange|GoldenDiffAll81M6Tanks)" ./internal/domain/tanks/...` -> PASS.
