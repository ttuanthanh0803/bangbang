# Parity Review: tank_thuytinh

- **Python**: `server/domain/actions/thuytinh_actions.py`
- **Go**: `server-go/internal/domain/tanks/thuytinh.go`
- **Status**: `verified`

## Findings
1. **Slot 0, Readiness & Rejected Casts**: Added `HandlesSlot0Cast()`, `IsReady()`, and changed rejected casts in `Cast` from `return true` to `return false`.
2. **Crystal CDR**: Switched slot 1 (`10000ms`), slot 2 (`25000ms`), and slot 10 (`6000ms`) cooldowns in `Cast` from `skillCooldown(a, ...)` to `self.SkillCooldown(a, ..., slot)` matching Python `self.skill_cooldown(..., slot)`.

## Function map
| Python (`server/domain/actions/thuytinh_actions.py`) | Go (`server-go/internal/domain/tanks/thuytinh.go`) | Status |
|---|---|---|
| `ThuyTinhActions.on_spawn` / `update` / `interrupt` | `ThuyTinhBehavior.OnSpawn` / `Update` / `Interrupt` | Parity verified |
| `ThuyTinhActions._create_wall` / `_remove_wall` | `ThuyTinhBehavior.createWall` / `removeWall` | Parity verified |
| `ThuyTinhActions._flight` | `ThuyTinhBehavior.HandleFlight` | Parity verified |
| `ThuyTinhActions.cast` | `ThuyTinhBehavior.Cast` | Fixed & verified |

## Cross-package callers/callees audit
- `arena.TankActor` (`HandlesSlot0Cast`, `IsReady`, `CooldownPacket`, `SkillCooldown`, `SetCooldown`, `PreventLethalHit`, `Shoot`), `arena.Arena` (`ActorsInOrder`, `AddObject`, `RemoveObject`, `RegisterDeadline`), `protocol.MsgCBattleSkill`.

## Tests added / run
- Added `server-go/internal/domain/tanks/thuytinh_parity_test.go`.
- `go test -race -count=1 -run "Test(Thor|ThuyTinh|GoldenDiffAll81M6Tanks)" ./internal/domain/tanks/...` -> PASS.
