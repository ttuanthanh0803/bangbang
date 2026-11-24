# Parity Review: tank_sniper

## Function map

| Python (`server/domain/actions/sniper_actions.py`) | Go (`server-go/internal/domain/tanks/sniper.go`) | Status |
|---|---|---|
| `SniperActions.__init__` / `_cooldown` / `on_spawn` | `newSniperBehavior` / `CooldownPacket` / `emitCD` / `OnSpawn` | Parity fixed (added `HandlesSlot0Cast`, `IsReady`, `Cooldowns` init, `ActiveCaster` guard) |
| `SniperActions.update` / `_end_special` / `interrupt` | `Update` / `endSpecial` / `Interrupt` | Parity fixed (`self.SkillCooldown(a, 15000, 2)`) |
| `SniperActions._bullet_hit` / `_event` / `cast` | `HandleFlight` / `Cast` / `checkTrap` | Parity fixed (`self.SkillCooldown`, `ActorsInOrder` stealth AoE on 376320 splash, 376330 strip, trap trigger/blast) |

## Cross-package callers/callees audit
- `TankActor.Cast` in `server-go/internal/domain/arena/actor.go`: uses `HandlesSlot0Cast()`, `IsReady()`, `CooldownPacket(...)`, and `ActiveCaster`.

## Findings
1. Missing `HandlesSlot0Cast`, `IsReady`, `Cooldowns` initialization in `OnSpawn`, and `ActiveCaster` guard on `emitCD`.
2. `skillCooldown(a, ...)` bypassed crystal CDR on `endSpecial`, E, and R casts.
3. `areaEnemyTargets` / `stripEnemyTargets` filtered out stealthed enemies in `376320` splash, `376330` strip, and trap trigger/blast.

## Tests added / run
- Added `server-go/internal/domain/tanks/sniper_parity_test.go` (`TestSniperParityCapabilitiesAndCrystalCDR`).
- Executed `go test -race -count=1 -run "Test(Sniper|Songoku|GoldenDiffAll81M6Tanks)" ./internal/domain/tanks/...`.
