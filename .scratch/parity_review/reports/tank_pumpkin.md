# Parity Review: tank_pumpkin

## Function map

| Python (`server/domain/actions/pumpkin_actions.py`) | Go (`server-go/internal/domain/tanks/pumpkin.go`) | Status |
|---|---|---|
| `PumpkinActions.__init__` / `_cooldown` / `on_spawn` | `newPumpkinBehavior` / `CooldownPacket` / `emitCD` / `OnSpawn` | Parity fixed (added `HandlesSlot0Cast`, `IsReady`, `CooldownPacket`, `syncECharge`, `ActiveCaster` guard) |
| `PumpkinActions.blocked` / `_speed` / `interrupt` / `on_control` / `update` | `Blocked` / `Speed` / `Interrupt` / `OnControl` / `Update` | Parity fixed (`self.SkillCooldown` for R/E regen, `syncECharge`) |
| `PumpkinActions.on_target_death` / `_spawn_ghost` / `_explosion` / `_flight` | `OnTargetDeath` / `spawnGhost` / `portalExplosion` / `HandleFlight` | Verified match |
| `PumpkinActions.cast` | `Cast` | Parity fixed (return `false` on rejected casts, `self.SkillCooldown`, `syncECharge`) |
| `PumpkinGhost` | `PumpkinGhostBehavior` | Verified match |

## Cross-package callers/callees audit
- `TankActor.Cast` and `TankActor.SkillCooldown` in `server-go/internal/domain/arena/actor.go`: returning `false` on rejected casts prevents spurious cooldowns; `slot=-1` for E charge regen applies crystal CDR.

## Findings
1. `PumpkinBehavior.Cast` returned `true` on rejected casts, causing `TankActor.Cast` to treat rejected casts as valid.
2. Missing `HandlesSlot0Cast`, `IsReady`, `CooldownPacket`, `syncECharge`, and `ActiveCaster` guard on `emitCD`.
3. `skillCooldown(a, ...)` bypassed crystal CDR on Space/R casts and E charge regen (`slot=-1`).

## Tests added / run
- Added `server-go/internal/domain/tanks/pumpkin_parity_test.go` (`TestPumpkinParityChargesAndCrystalCDR`).
- Executed `go test -race -count=1 -run "Test(Pikachu|Pumpkin|GoldenDiffAll81M6Tanks)" ./internal/domain/tanks/...`.
