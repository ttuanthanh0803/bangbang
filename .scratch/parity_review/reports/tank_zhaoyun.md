# Parity Review: tank_zhaoyun

- **Python**: `server/domain/actions/zhaoyun_actions.py`
- **Go**: `server-go/internal/domain/tanks/zhaoyun.go`
- **Status**: `verified`

## Findings
1. **Readiness & Deadlines**: Added `IsReady() bool { return t.ready != nil }` and moved `a.RegisterDeadline(&t.eNextCharge, &t.rNextCharge)` from dead `Init` into `OnSpawn`.
2. **Charge Sync**: Added `syncCharges(self)` and called it in `OnSpawn`, `OnDamage`, `Update`, and `Cast` so `Cooldowns.Get(1).Charges` and `Cooldowns.Get(10).Charges` stay in sync.

## Function map
| Python (`server/domain/actions/zhaoyun_actions.py`) | Go (`server-go/internal/domain/tanks/zhaoyun.go`) | Status |
|---|---|---|
| `ZhaoYunActions.on_spawn` / `on_damage` | `ZhaoYunBehavior.OnSpawn` / `OnDamage` | Fixed & verified |
| `ZhaoYunActions.update` / `interrupt` | `ZhaoYunBehavior.Update` / `Interrupt` | Fixed & verified |
| `ZhaoYunActions.cast` / `step_dash` | `ZhaoYunBehavior.Cast` / `stepDash` | Fixed & verified |

## Cross-package callers/callees audit
- `arena.TankActor` (`HandlesSlot0Cast`, `IsReady`, `CooldownPacket`, `SkillCooldown`, `SetCooldown`, `AttrBonus`, `Shoot`), `arena.Arena` (`ActorsInOrder`, `RegisterDeadline`), `protocol.MsgCBattleSkill`.

## Tests added / run
- Added `server-go/internal/domain/tanks/zhaoyun_parity_test.go`.
- `go test -race -count=1 -run "Test(ZhaoYun|Zhuge|GoldenDiffAll81M6Tanks)" ./internal/domain/tanks/...` -> PASS.
