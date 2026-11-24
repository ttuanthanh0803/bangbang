# Parity Review: tank_zhuge

- **Python**: `server/domain/actions/zhuge_actions.py`
- **Go**: `server-go/internal/domain/tanks/zhuge.go`
- **Status**: `verified`

## Findings
1. **Cooldown Emit Guard**: Guarded `emitCD` on slot 0 in `Cast` with `a.ActiveCaster != self` matching other slots.
2. **Weather, Guard & Crystal CDR**: Verified `HandlesSlot0Cast()`, `CooldownPacket`, `SkillCooldown` crystal CDR, `tryGuard` / `EffectBlocked` / `BlockHit`, and AoE parity.

## Function map
| Python (`server/domain/actions/zhuge_actions.py`) | Go (`server-go/internal/domain/tanks/zhuge.go`) | Status |
|---|---|---|
| `ZhugeActions.on_spawn` / `update` | `ZhugeBehavior.OnSpawn` / `Update` | Parity verified |
| `ZhugeActions._guard` / `block_hit` | `ZhugeBehavior.tryGuard` / `BlockHit` | Parity verified |
| `ZhugeActions._flight` / `_bullet_hit` | `ZhugeBehavior.HandleFlight` | Parity verified |
| `ZhugeActions.cast` | `ZhugeBehavior.Cast` | Fixed & verified |

## Cross-package callers/callees audit
- `arena.TankActor` (`HandlesSlot0Cast`, `CooldownPacket`, `SkillCooldown`, `SetCooldown`, `AddMP`, `Shoot`), `arena.Arena` (`ActorsInOrder`, `AddObject`, `RemoveObject`), `protocol.MsgCBattleSkill`.

## Tests added / run
- Added `server-go/internal/domain/tanks/zhuge_parity_test.go`.
- `go test -race -count=1 -run "Test(ZhaoYun|Zhuge|GoldenDiffAll81M6Tanks)" ./internal/domain/tanks/...` -> PASS.
