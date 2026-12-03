# Parity Review: tank_tsubasa

- **Python**: `server/domain/actions/tsubasa_actions.py`
- **Go**: `server-go/internal/domain/tanks/tsubasa.go`
- **Status**: `verified`

## Findings
1. **Readiness & Cooldown Emit**: Added `IsReady() bool { return t.ready != nil }` and guarded `emitCD` in `Cast` with `a.ActiveCaster != self`.
2. **Crystal CDR & Charge Sync**: Switched `Update` (`-1`) and `Cast` (`slot`, `-1`) from `skillCooldown(a, ...)` to `self.SkillCooldown(a, ..., slot)` and synced `syncESlot(self)` in `Update` and `Cast`.

## Function map
| Python (`server/domain/actions/tsubasa_actions.py`) | Go (`server-go/internal/domain/tanks/tsubasa.go`) | Status |
|---|---|---|
| `TsubasaActions.on_spawn` / `update` | `TsubasaBehavior.OnSpawn` / `Update` | Fixed & verified |
| `TsubasaActions.reflect_projectile` / `handle` | `TsubasaBehavior.AbsorbProjectile` / `HandleInput` | Parity verified |
| `TsubasaActions._hit` / `_flight` | `TsubasaBehavior.hitTarget` / `HandleFlight` | Parity verified |
| `TsubasaActions.cast` / `tsubasa_dash` | `TsubasaBehavior.Cast` / `stepDash` | Fixed & verified |

## Cross-package callers/callees audit
- `arena.TankActor` (`HandlesSlot0Cast`, `IsReady`, `CooldownPacket`, `SkillCooldown`, `SetCooldown`, `AddResource`, `Shoot`), `arena.Arena` (`ActorsInOrder`, `RegisterDeadline`), `protocol.MsgCBattleSkill`.

## Tests added / run
- Added `server-go/internal/domain/tanks/tsubasa_parity_test.go`.
- `go test -race -count=1 -run "Test(Transformer|TsubasaParity|GoldenDiffAll81M6Tanks)" ./internal/domain/tanks/...` -> PASS.
