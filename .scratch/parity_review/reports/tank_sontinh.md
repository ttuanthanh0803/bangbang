# Parity Review: tank_sontinh

- **Python**: `server/domain/actions/sontinh_actions.py`
- **Go**: `server-go/internal/domain/tanks/sontinh.go`
- **Status**: `verified`

## Findings
1. **Readiness & Cooldown Emit**: Added `IsReady()` and `ActiveCaster` guard on `emitCD`.
2. **Deadlines & Cooldowns Init**: Registered `&t.formEnd` and `&t.rageUntil` via `RegisterDeadline` and initialized `Cooldowns` in `OnSpawn`.
3. **Crystal CDR**: Switched cooldowns in `endRage`, `Interrupt`, `endForm`, and `Cast` to `self.SkillCooldown(a, ..., slot)`.
4. **Stealth AoE Parity**: Used `a.ActorsInOrder()` for `HandleFlight` (`326331`), `son_land`, and `son_curse_area` so stealthed enemies are hit matching Python `enemies(self, area=True)`.

## Function map
| Python (`server/domain/actions/sontinh_actions.py`) | Go (`server-go/internal/domain/tanks/sontinh.go`) | Status |
|---|---|---|
| `SonTinhActions.cast` | `SonTinhBehavior.Cast` | Parity verified |
| `SonTinhActions.on_spawn` | `SonTinhBehavior.OnSpawn` | Parity verified |
| `SonTinhActions.update` | `SonTinhBehavior.Update` | Parity verified |
| `SonTinhActions.interrupt` | `SonTinhBehavior.Interrupt` | Parity verified |
| `SonTinhActions.handle_flight` | `SonTinhBehavior.HandleFlight` | Parity verified |
| `SonTinhActions.end_rage` / `end_form` | `SonTinhBehavior.endRage` / `endForm` | Parity verified |

## Cross-package callers/callees audit
- `arena.TankActor` (`Cooldowns`, `SkillCooldown`, `SetCooldown`, `HandlesSlot0Cast`, `IsReady`, `CooldownPacket`, `ActiveCaster`), `arena.Arena` (`RegisterDeadline`, `ActorsInOrder`, `ShiftAll`), `protocol.MsgCBattleSkill`.

## Tests added / run
- Added `server-go/internal/domain/tanks/sontinh_parity_test.go`.
- `go test -race -count=1 -run "Test(SonTinh|Spider|GoldenDiffAll81M6Tanks)" ./internal/domain/tanks/...` -> `ok` (`7.958s`).
