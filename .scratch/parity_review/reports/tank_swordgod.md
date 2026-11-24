# Parity Review: tank_swordgod

- **Python**: `server/domain/actions/swordgod_actions.py`
- **Go**: `server-go/internal/domain/tanks/swordgod.go`
- **Status**: `verified`

## Findings
1. **Slot 0 & Rejected Casts**: Added `HandlesSlot0Cast() bool { return true }` and changed rejected cast branches in `Cast` from `return slot == 0` to `return false`.
2. **Charge Sync & Deadlines**: Added `syncECharge(self)` and registered `&t.eNextCharge`, `&t.walkPrev`, `&t.walkEnd`, `&t.walkNextAt` in `OnSpawn`.
3. **Crystal CDR**: Switched charge regen to `self.SkillCooldown(a, 6000, -1)` and skill cooldowns to `self.SkillCooldown(a, ..., slot)` matching Python `self.skill_cooldown(6000)` / `self.skill_cooldown(..., slot)`.

## Function map
| Python (`server/domain/actions/swordgod_actions.py`) | Go (`server-go/internal/domain/tanks/swordgod.go`) | Status |
|---|---|---|
| `SwordGodActions.on_spawn` | `SwordGodBehavior.OnSpawn` | Fixed & verified |
| `SwordGodActions.update` | `SwordGodBehavior.Update` | Fixed & verified |
| `SwordGodActions._blade` / `_flight` | `SwordGodBehavior.HandleFlight` | Parity verified |
| `SwordGodActions.cast` | `SwordGodBehavior.Cast` | Fixed & verified |

## Cross-package callers/callees audit
- `arena.TankActor` (`HandlesSlot0Cast`, `CooldownPacket`, `SkillCooldown`, `SetCooldown`, `Cleanse`, `AddMP`, `Shoot`), `arena.Arena` (`ActorsInOrder`, `RegisterDeadline`), `protocol.MsgCBattleSkill`.

## Tests added / run
- Added `server-go/internal/domain/tanks/swordgod_parity_test.go`.
- `go test -race -count=1 -run "Test(Superman|SwordGod|GoldenDiffAll81M6Tanks)" ./internal/domain/tanks/...` -> PASS.
