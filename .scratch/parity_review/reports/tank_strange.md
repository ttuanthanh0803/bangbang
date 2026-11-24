# Parity Review: tank_strange

- **Python**: `server/domain/actions/strange_actions.py`
- **Go**: `server-go/internal/domain/tanks/strange.go`
- **Status**: `verified`

## Findings
1. **Slot 0 & Readiness**: Added `HandlesSlot0Cast() bool { return true }` and `IsReady() bool { return t.ready != nil }`.
2. **Rejected Cast Return**: Changed rejected cast branches in `Cast` from `return slot == 0` to `return false` so rejected slot-0 casts do not strip stealth.
3. **Crystal CDR**: Switched `Cast` cooldown calculation from `skillCooldown(a, baseCD)` to `self.SkillCooldown(a, baseCD, slot)` matching Python `self.skill_cooldown(..., slot)`.

## Function map
| Python (`server/domain/actions/strange_actions.py`) | Go (`server-go/internal/domain/tanks/strange.go`) | Status |
|---|---|---|
| `StrangeActions.on_spawn` | `StrangeBehavior.OnSpawn` | Parity verified |
| `StrangeActions.interrupt` / `on_target_death` | `StrangeBehavior.Interrupt` / `OnTargetDeath` | Parity verified |
| `StrangeActions._grant_shield` / `remove_buff` | `StrangeBehavior.grantShield` / `RemoveBuff` | Parity verified |
| `StrangeActions._reveal` / `_flight` | `StrangeBehavior.revealPulse` / `HandleFlight` | Parity verified |
| `StrangeActions.cast` | `StrangeBehavior.Cast` | Fixed & verified |

## Cross-package callers/callees audit
- `arena.TankActor` (`HandlesSlot0Cast`, `IsReady`, `CooldownPacket`, `SkillCooldown`, `SetCooldown`, `SpawnSummon`, `Shoot`), `arena.Arena` (`ActorsInOrder`, `AddObject`, `RemoveObject`, `RegisterDeadline`), `protocol.MsgCBattleSkill`.

## Tests added / run
- Added `server-go/internal/domain/tanks/strange_parity_test.go`.
- `go test -race -count=1 -run "Test(StoneGod|Strange|GoldenDiffAll81M6Tanks)" ./internal/domain/tanks/...` -> PASS.
