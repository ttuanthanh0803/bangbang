# Parity Review: tank_spider

- **Python**: `server/domain/actions/spider_actions.py`
- **Go**: `server-go/internal/domain/tanks/spider.go`
- **Status**: `verified`

## Findings
1. **Slot 0 & Charge Sync**: Added `HandlesSlot0Cast()`, `syncRCharge(self)`, and `ActiveCaster` guard on `emitCD`.
2. **Deadlines & Spawn Sync**: Registered `&t.rNextCharge` via `RegisterDeadline` and synced `r` charges in `OnSpawn`.
3. **Crystal CDR**: Switched cooldowns to `self.SkillCooldown` (`-1` for charge regen in `Update`/`fieldClock`, `slot` for inter-cast cooldown in `Cast`) and synced `r` charges across `Update`, `Cast`, and `fieldClock`.
4. **Stealth AoE Parity**: Used `a.ActorsInOrder()` in `stepWebTick`, `Cast` field, `stepDash`, and `stepFieldPresence` so stealthed enemies are hit matching Python.

## Function map
| Python (`server/domain/actions/spider_actions.py`) | Go (`server-go/internal/domain/tanks/spider.go`) | Status |
|---|---|---|
| `SpiderActions.cast` | `SpiderBehavior.Cast` | Parity verified |
| `SpiderActions.on_spawn` | `SpiderBehavior.OnSpawn` | Parity verified |
| `SpiderActions.update` | `SpiderBehavior.Update` | Parity verified |
| `SpiderActions.step_web_tick` | `SpiderBehavior.stepWebTick` | Parity verified |
| `SpiderActions.step_dash` | `SpiderBehavior.stepDash` | Parity verified |
| `SpiderActions.step_field_presence` / `field_clock` | `SpiderBehavior.stepFieldPresence` / `fieldClock` | Parity verified |

## Cross-package callers/callees audit
- `arena.TankActor` (`Cooldowns`, `SkillCooldown`, `SetCooldown`, `HandlesSlot0Cast`, `CooldownPacket`, `ActiveCaster`), `arena.Arena` (`RegisterDeadline`, `ActorsInOrder`, `ShiftAll`), `protocol.MsgCBattleSkill`.

## Tests added / run
- Added `server-go/internal/domain/tanks/spider_parity_test.go`.
- `go test -race -count=1 -run "Test(SonTinh|Spider|GoldenDiffAll81M6Tanks)" ./internal/domain/tanks/...` -> `ok` (`7.958s`).
