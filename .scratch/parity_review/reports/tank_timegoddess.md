# Parity Review: tank_timegoddess

- **Python**: `server/domain/actions/timegoddess_actions.py`
- **Go**: `server-go/internal/domain/tanks/timegoddess.go`
- **Status**: `verified`

## Findings
1. **Slot 0 & Rejected Casts**: Added `HandlesSlot0Cast() bool { return true }` and changed rejected cast branches in `Cast` from `return slot == 0` to `return false`.
2. **Crystal CDR**: Switched `Cast` cooldown calculation for slots `1`, `2`, `10` from `skillCooldown(a, ...)` to `self.SkillCooldown(a, ..., slot)` matching Python `self.skill_cooldown(..., slot)`.

## Function map
| Python (`server/domain/actions/timegoddess_actions.py`) | Go (`server-go/internal/domain/tanks/timegoddess.go`) | Status |
|---|---|---|
| `TimeGoddessActions.on_spawn` / `on_damage` | `TimeGoddessBehavior.OnSpawn` / `OnDamage` | Parity verified |
| `TimeGoddessActions._flight` / `_impact` | `TimeGoddessBehavior.HandleFlight` / `impact` | Parity verified |
| `TimeGoddessActions.cast` | `TimeGoddessBehavior.Cast` | Fixed & verified |
| `TimeGuardian._event` | `timeGuardianBehavior.step` | Parity verified |

## Cross-package callers/callees audit
- `arena.TankActor` (`HandlesSlot0Cast`, `CooldownPacket`, `SkillCooldown`, `SetCooldown`, `AddResource`, `SpawnSummon`, `Shoot`), `arena.Arena` (`ActorsInOrder`, `RegisterDeadline`), `protocol.MsgCBattleSkill`.

## Tests added / run
- Added `server-go/internal/domain/tanks/timegoddess_parity_test.go`.
- `go test -race -count=1 -run "Test(TimeGoddess|TimeHunter|GoldenDiffAll81M6Tanks)" ./internal/domain/tanks/...` -> PASS.
