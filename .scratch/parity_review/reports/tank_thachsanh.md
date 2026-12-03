# Parity Review: tank_thachsanh

- **Python**: `server/domain/actions/thachsanh_actions.py`
- **Go**: `server-go/internal/domain/tanks/thachsanh.go`
- **Status**: `verified`

## Findings
1. **Slot 0 & Rejected Casts**: Added `HandlesSlot0Cast() bool { return true }` and changed rejected cast branches in `Cast` from `return slot == 0` to `return false`.
2. **Crystal CDR**: Switched `Cast` cooldown calculation from `skillCooldown(a, baseCD)` to `self.SkillCooldown(a, baseCD, slot)` matching Python `self.skill_cooldown(..., slot)`.

## Function map
| Python (`server/domain/actions/thachsanh_actions.py`) | Go (`server-go/internal/domain/tanks/thachsanh.go`) | Status |
|---|---|---|
| `ThachSanhActions.on_spawn` / `remove_buff` | `ThachSanhBehavior.OnSpawn` / `RemoveBuff` | Parity verified |
| `ThachSanhActions.interrupt` / `_reward` | `ThachSanhBehavior.Interrupt` / `reward` | Parity verified |
| `ThachSanhActions._hit` / `_flight` | `ThachSanhBehavior.hitTarget` / `HandleFlight` | Parity verified |
| `ThachSanhActions.cast` | `ThachSanhBehavior.Cast` | Fixed & verified |

## Cross-package callers/callees audit
- `arena.TankActor` (`HandlesSlot0Cast`, `CooldownPacket`, `SkillCooldown`, `SetCooldown`, `AttrBonus`, `Damage`, `Shoot`), `arena.Arena` (`ActorsInOrder`), `protocol.MsgCBattleSkill`.

## Tests added / run
- Added `server-go/internal/domain/tanks/thachsanh_parity_test.go`.
- `go test -race -count=1 -run "Test(Teddy|ThachSanh|GoldenDiffAll81M6Tanks)" ./internal/domain/tanks/...` -> PASS.
