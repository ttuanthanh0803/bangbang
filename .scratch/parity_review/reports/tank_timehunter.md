# Parity Review: tank_timehunter

- **Python**: `server/domain/actions/timehunter_actions.py`
- **Go**: `server-go/internal/domain/tanks/timehunter.go`
- **Status**: `verified`

## Findings
1. **Slot 0, Readiness & Rejected Casts**: Added `HandlesSlot0Cast()`, `IsReady()`, and changed rejected cast branches in `Cast` from `return slot == 0` / `return true` to `return false`.
2. **Crystal CDR**: Switched `Cast` cooldown calculation from `skillCooldown(a, baseCD)` to `self.SkillCooldown(a, baseCD, slot)` matching Python `self.skill_cooldown(..., slot)`.
3. **Stealth AoE Parity**: Switched `OnBasicDamage` and wormhole explosion (`325501`) in `Cast` to iterate `a.ActorsInOrder()` directly matching Python `self.arena.actors.values()`.

## Function map
| Python (`server/domain/actions/timehunter_actions.py`) | Go (`server-go/internal/domain/tanks/timehunter.go`) | Status |
|---|---|---|
| `TimeHunterActions.on_spawn` / `update` / `interrupt` | `TimeHunterBehavior.OnSpawn` / `Update` / `Interrupt` | Parity verified |
| `TimeHunterActions.on_basic_damage` | `TimeHunterBehavior.OnBasicDamage` | Fixed & verified |
| `TimeHunterActions._pulse` | `TimeHunterBehavior.pulse` | Parity verified |
| `TimeHunterActions.cast` / `time_worm_end` | `TimeHunterBehavior.Cast` | Fixed & verified |

## Cross-package callers/callees audit
- `arena.TankActor` (`HandlesSlot0Cast`, `IsReady`, `CooldownPacket`, `SkillCooldown`, `SetCooldown`, `CommitHP`, `Shoot`), `arena.Arena` (`ActorsInOrder`, `AddObject`, `RemoveObject`, `RegisterDeadline`), `protocol.MsgCBattleSkill`.

## Tests added / run
- Added `server-go/internal/domain/tanks/timehunter_parity_test.go`.
- `go test -race -count=1 -run "Test(TimeGoddess|TimeHunter|GoldenDiffAll81M6Tanks)" ./internal/domain/tanks/...` -> PASS.
