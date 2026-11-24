# Parity Review: tank_sponge

- **Python**: `server/domain/actions/sponge_actions.py`
- **Go**: `server-go/internal/domain/tanks/sponge.go`
- **Status**: `verified`

## Findings
1. **Slot 0 Handling**: Added `HandlesSlot0Cast() bool { return true }` so rejected slot-0 casts do not fall back or strip stealth.
2. **Stealth AoE Parity**: Updated `SpongeBehavior.area` to iterate `a.ActorsInOrder()` directly instead of `areaEnemyTargets` so stealthed enemies are hit matching Python `self.arena.actors.values()`.

## Function map
| Python (`server/domain/actions/sponge_actions.py`) | Go (`server-go/internal/domain/tanks/sponge.go`) | Status |
|---|---|---|
| `SpongeActions.on_spawn` | `SpongeBehavior.OnSpawn` | Parity verified |
| `SpongeActions._lob` | `SpongeBehavior.lob` | Parity verified |
| `SpongeActions._passive` | `SpongeBehavior.passive` | Parity verified |
| `SpongeActions._area` | `SpongeBehavior.area` | Fixed & verified |
| `SpongeActions._flight` | `SpongeBehavior.HandleFlight` | Parity verified |
| `SpongeActions._event` (`sponge_pickup`) | `SpongeBehavior.checkSoap` | Parity verified |
| `SpongeActions.cast` | `SpongeBehavior.Cast` | Parity verified |

## Cross-package callers/callees audit
- `arena.TankActor` (`HandlesSlot0Cast`, `CooldownPacket`, `SkillCooldown`, `RestoreHP`, `Shoot`, `ProjectileBlockedInArena`), `arena.Arena` (`ActorsInOrder`, `AddObject`, `RemoveObject`, `RegisterDeadline`), `protocol.MsgCBattleSkill`.

## Tests added / run
- Added `server-go/internal/domain/tanks/sponge_parity_test.go`.
- `go test -race -count=1 -run "Test(Sponge|StarLord|GoldenDiffAll81M6Tanks)" ./internal/domain/tanks/...` -> PASS.
