# Parity Review: tank_teddy

- **Python**: `server/domain/actions/teddy_actions.py`
- **Go**: `server-go/internal/domain/tanks/teddy.go`
- **Status**: `verified`

## Findings
- No Go implementation gaps found: `HandlesSlot0Cast()`, `Cooldowns.Delete(10)` in `OnSpawn`, `CooldownPacket`, `startSlotCooldown` crystal CDR, and `a.ActorsInOrder()` stealth AoE in `HandleFlight` (`306301`) all match Python.

## Function map
| Python (`server/domain/actions/teddy_actions.py`) | Go (`server-go/internal/domain/tanks/teddy.go`) | Status |
|---|---|---|
| `TeddyActions.on_bullet_hit` | `TeddyBehavior.OnBulletHit` | Parity verified |
| `TeddyActions._flight` | `TeddyBehavior.HandleFlight` | Parity verified |
| `TeddyActions.cast` | `TeddyBehavior.Cast` | Parity verified |

## Cross-package callers/callees audit
- `arena.TankActor` (`HandlesSlot0Cast`, `CooldownPacket`, `SkillCooldown`, `RestoreHP`, `Cleanse`, `Shoot`), `arena.Arena` (`ActorsInOrder`), `protocol.MsgCBattleSkill`.

## Tests added / run
- Added `server-go/internal/domain/tanks/teddy_parity_test.go`.
- `go test -race -count=1 -run "Test(Teddy|ThachSanh|GoldenDiffAll81M6Tanks)" ./internal/domain/tanks/...` -> PASS.
