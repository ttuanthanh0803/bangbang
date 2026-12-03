# Parity Review: tank_wukong

- **Python**: `server/domain/actions/wukong_actions.py`
- **Go**: `server-go/internal/domain/tanks/wukong.go`
- **Status**: `verified`

## Findings
1. **Slot 0 & Readiness**: Added `HandlesSlot0Cast() bool { return true }` and `IsReady() bool { return t.ready != nil }`.
2. **Cooldown Emit Guard**: Guarded `emitCD` in `Cast` with `a.ActiveCaster != self` so `TankActor.Cast` does not double-emit cooldown packets.

## Function map
| Python (`server/domain/actions/wukong_actions.py`) | Go (`server-go/internal/domain/tanks/wukong.go`) | Status |
|---|---|---|
| `WukongActions.on_spawn` / `remove_buff` | `WukongBehavior.OnSpawn` / `RemoveBuff` | Parity verified |
| `WukongActions.on_skill_damage` / `interrupt` | `WukongBehavior.OnSkillDamage` / `Interrupt` | Parity verified |
| `WukongActions._event` (`wukong_hit` / `land`) | `WukongBehavior.Cast` | Fixed & verified |

## Cross-package callers/callees audit
- `arena.TankActor` (`HandlesSlot0Cast`, `IsReady`, `CooldownPacket`, `SkillCooldown`, `SetCooldown`, `AddBuffShield`, `Shoot`), `arena.Arena` (`ActorsInOrder`, `AddObject`, `RemoveObject`), `protocol.MsgCBattleSkill`.

## Tests added / run
- Added `server-go/internal/domain/tanks/wukong_parity_test.go`.
- `go test -race -count=1 -run "Test(Wolf|Wukong|GoldenDiffAll81M6Tanks)" ./internal/domain/tanks/...` -> PASS.
