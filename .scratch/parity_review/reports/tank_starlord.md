# Parity Review: tank_starlord

- **Python**: `server/domain/actions/starlord_actions.py`
- **Go**: `server-go/internal/domain/tanks/starlord.go`
- **Status**: `verified`

## Findings
1. **Slot 0 & Readiness**: Added `HandlesSlot0Cast() bool { return true }` and `IsReady() bool { return s.ready != nil }` matching Python `self.ready is not None`.
2. **AoE, Burn, Sweep & Jump**: Verified `areaEnemyTargets` matches Python `_enemies` (`is_area_targetable()`), burn replacement/stacking, sweep ticks, and jump takeoff/land/push logic.

## Function map
| Python (`server/domain/actions/starlord_actions.py`) | Go (`server-go/internal/domain/tanks/starlord.go`) | Status |
|---|---|---|
| `StarLordActions.on_spawn` | `StarLordBehavior.OnSpawn` | Parity verified |
| `StarLordActions.blocked` / `_speed` / `cc_immune` | `StarLordBehavior.Blocked` / `Speed` / `CCImmune` | Parity verified |
| `StarLordActions.interrupt` | `StarLordBehavior.Interrupt` | Parity verified |
| `StarLordActions._burn` / `_hit` | `StarLordBehavior.applyBurn` / `hit` | Parity verified |
| `StarLordActions._flight` | `StarLordBehavior.HandleFlight` | Parity verified |
| `StarLordActions._event` (`star_sweep` / `star_takeoff` / `star_land`) | `StarLordBehavior.queueSweep` / `Cast` | Parity verified |

## Cross-package callers/callees audit
- `arena.TankActor` (`HandlesSlot0Cast`, `IsReady`, `CooldownPacket`, `SkillCooldown`, `SetCooldown`, `Damage`, `RestoreHP`, `Shoot`), `arena.Arena` (`ActorsInOrder`, `AddObject`, `RemoveObject`, `RegisterDeadline`), `protocol.MsgCBattleSkill`.

## Tests added / run
- Added `server-go/internal/domain/tanks/starlord_parity_test.go`.
- `go test -race -count=1 -run "Test(Sponge|StarLord|GoldenDiffAll81M6Tanks)" ./internal/domain/tanks/...` -> PASS.
