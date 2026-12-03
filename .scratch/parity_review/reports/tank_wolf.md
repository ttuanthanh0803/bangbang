# Parity Review: tank_wolf

- **Python**: `server/domain/actions/wolf_actions.py`
- **Go**: `server-go/internal/domain/tanks/wolf.go`
- **Status**: `verified`

## Findings
1. **Deadline Registration**: Moved `a.RegisterDeadline(&t.rNextCharge, &t.passiveReadyAt, &t.counterReadyAt)` from dead `Init` into `OnSpawn`.
2. **Charges, Crystal CDR & Taunt**: Verified `HandlesSlot0Cast()`, `syncRSlot`, `SkillCooldown`, `stepTaunt`, and `areaEnemyTargets` parity.

## Function map
| Python (`server/domain/actions/wolf_actions.py`) | Go (`server-go/internal/domain/tanks/wolf.go`) | Status |
|---|---|---|
| `WolfActions.on_spawn` / `update` | `WolfBehavior.OnSpawn` / `Update` | Fixed & verified |
| `WolfActions._hit` / `_r` / `on_basic_damage` | `WolfBehavior.hit` / `castR` / `OnBasicDamage` | Parity verified |
| `WolfActions._taunt` / `_taunt_step` | `WolfBehavior.taunt` / `stepTaunt` | Parity verified |
| `WolfActions.cast` / `wolf_dash` | `WolfBehavior.Cast` / `stepDash` | Parity verified |

## Cross-package callers/callees audit
- `arena.TankActor` (`HandlesSlot0Cast`, `CooldownPacket`, `SkillCooldown`, `SetCooldown`, `Damage`, `Shoot`), `arena.Arena` (`ActorsInOrder`, `RegisterDeadline`), `protocol.MsgCBattleSkill`.

## Tests added / run
- Added `server-go/internal/domain/tanks/wolf_parity_test.go`.
- `go test -race -count=1 -run "Test(Wolf|Wukong|GoldenDiffAll81M6Tanks)" ./internal/domain/tanks/...` -> PASS.
