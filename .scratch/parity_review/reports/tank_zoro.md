# Parity Review: tank_zoro

- **Python**: `server/domain/actions/zoro_actions.py`
- **Go**: `server-go/internal/domain/tanks/zoro.go`
- **Status**: `verified`

## Findings
1. **Slot 0 & Readiness**: Added `HandlesSlot0Cast() bool { return true }` and `IsReady() bool { return t.ready != nil }`.
2. **Charge Sync**: Added `syncSpaceCharge(self)` and called it in `OnSpawn`, `basicHit`, `Update`, and `Cast` so `Cooldowns.Get(2).Charges` stays in sync.
3. **Crystal CDR & Cooldown Emit**: Switched `Update` (`-1`) and `Cast` (`slot`, `-1`) from `skillCooldown(a, ...)` to `self.SkillCooldown(a, ..., slot)` and guarded `emitCD` in `Cast` with `a.ActiveCaster != self`.

## Function map
| Python (`server/domain/actions/zoro_actions.py`) | Go (`server-go/internal/domain/tanks/zoro.go`) | Status |
|---|---|---|
| `ZoroActions.on_spawn` / `update` | `ZoroBehavior.OnSpawn` / `Update` | Fixed & verified |
| `ZoroActions._basic_hit` / `_skill_hit` | `ZoroBehavior.basicHit` / `skillHit` | Fixed & verified |
| `ZoroActions.reflect_projectile` / `handle` | `ZoroBehavior.AbsorbProjectile` / `HandleInput` | Parity verified |
| `ZoroActions.cast` | `ZoroBehavior.Cast` | Fixed & verified |

## Cross-package callers/callees audit
- `arena.TankActor` (`HandlesSlot0Cast`, `IsReady`, `CooldownPacket`, `SkillCooldown`, `SetCooldown`, `RestoreHP`, `Shoot`), `arena.Arena` (`RegisterDeadline`), `protocol.MsgCBattleSkill`.

## Tests added / run
- Added `server-go/internal/domain/tanks/zoro_parity_test.go`.
- `go test -race -count=1 -run "Test(Zoro|GoldenDiffAll81M6Tanks)" ./internal/domain/tanks/...` -> PASS.
