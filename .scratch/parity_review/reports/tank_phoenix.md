# Parity Review: tank_phoenix

## Function map

| Python (`server/domain/actions/phoenix_actions.py`) | Go (`server-go/internal/domain/tanks/phoenix.go`) | Status |
|---|---|---|
| `PhoenixActions.__init__` / `on_spawn` | `NewPhoenixBehavior` / `OnSpawn` | Parity fixed (registered `eSecondUntil` deadline & initialized `Cooldowns` in `OnSpawn`) |
| `PhoenixActions._cooldown` | `CooldownPacket` / `emitCD` | Parity fixed (added `HandlesSlot0Cast`, `CooldownPacket`, `ActiveCaster` guard) |
| `PhoenixActions._speed` / `blocked` / `_burn` / `_hurt` | `SpeedOverride` / `Blocked` / `burn` / `hurt` | Verified match |
| `PhoenixActions._end_dash` / `_end_egg` / `on_shield_break` / `interrupt` / `update` | `endDash` / `endEgg` / `OnShieldBreak` / `Interrupt` / `Update` | Parity fixed (`ActorsInOrder` stealth AoE on `endEgg`) |
| `PhoenixActions._event` / `cast` | `Cast` / `stepDash` / `stepTrail` | Parity fixed (`self.SkillCooldown`, `ActorsInOrder` stealth AoE on R/egg/dash/trail) |

## Cross-package callers/callees audit
- `TankActor.Cast` in `server-go/internal/domain/arena/actor.go`: uses `HandlesSlot0Cast()`, `CooldownPacket(...)`, and `ActiveCaster`.

## Findings
1. `Init` was not called by `arena`; moved `RegisterDeadline(&t.eSecondUntil)` into `OnSpawn`.
2. Missing `HandlesSlot0Cast`, `CooldownPacket`, `Cooldowns` initialization in `OnSpawn`, and `ActiveCaster` guard on `emitCD`.
3. `skillCooldown(a, baseCD)` bypassed crystal CDR (`self.SkillCooldown(a, baseCD, slot)`).
4. `areaEnemyTargets` filtered out stealthed enemies in `endEgg`, R AoE, egg ticks, dash, and trail.

## Tests added / run
- Added `server-go/internal/domain/tanks/phoenix_parity_test.go` (`TestPhoenixParityCrystalCDRAndStealthAoE`).
- Executed `go test -race -count=1 -run "Test(Pegasus|Phoenix|GoldenDiffAll81M6Tanks)" ./internal/domain/tanks/...`.
