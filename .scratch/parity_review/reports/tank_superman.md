# Parity Review: tank_superman

- **Python**: `server/domain/actions/superman_actions.py`
- **Go**: `server-go/internal/domain/tanks/superman.go`
- **Status**: `verified`

## Findings
1. **Crystal CDR**: Switched `Cast` cooldown calculation from `skillCooldown(a, baseCD)` to `self.SkillCooldown(a, baseCD, slot)` matching Python `self.skill_cooldown(..., slot)`.
2. **Aura, Dash, Landing & Slot 10**: Verified `Cooldowns.Delete(10)` in `OnSpawn`, `HandlesSlot0Cast()`, `stepAura`, `stepDash`, and `Cast` slot 2 targeting (`IsUntargetable`, `TeamVisible`).

## Function map
| Python (`server/domain/actions/superman_actions.py`) | Go (`server-go/internal/domain/tanks/superman.go`) | Status |
|---|---|---|
| `SupermanActions.on_spawn` | `SupermanBehavior.OnSpawn` | Parity verified |
| `SupermanActions.interrupt` | `SupermanBehavior.Interrupt` | Parity verified |
| `SupermanActions._event` (`superman_aura` / `dash` / `landing`) | `SupermanBehavior.stepAura` / `stepDash` / `Cast` | Parity verified |
| `SupermanActions.cast` | `SupermanBehavior.Cast` | Fixed & verified |

## Cross-package callers/callees audit
- `arena.TankActor` (`HandlesSlot0Cast`, `SkillCooldown`, `SetCooldown`, `TeamVisible`, `SetMotion`, `Shoot`), `arena.Arena` (`ActorsInOrder`, `AddObject`, `RemoveObject`, `RegisterDeadline`), `protocol.MsgCBattleSkill`.

## Tests added / run
- Added `server-go/internal/domain/tanks/superman_parity_test.go`.
- `go test -race -count=1 -run "Test(Superman|SwordGod|GoldenDiffAll81M6Tanks)" ./internal/domain/tanks/...` -> PASS.
