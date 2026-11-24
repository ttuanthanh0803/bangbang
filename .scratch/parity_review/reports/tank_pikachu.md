# Parity Review: tank_pikachu

## Function map

| Python (`server/domain/actions/pikachu_actions.py`) | Go (`server-go/internal/domain/tanks/pikachu.go`) | Status |
|---|---|---|
| `PikachuActions.__init__` / `_cooldown` | `newPikachuBehavior` / `CooldownPacket` / `emitCD` / `syncRCharge` | Parity fixed (added `HandlesSlot0Cast`, `IsReady`, `syncRCharge`, `ActiveCaster` guard) |
| `PikachuActions.update` / `blocked` / `interrupt` | `Update` / `Blocked` / `Interrupt` | Parity fixed (`self.SkillCooldown(a, 6000, -1)` + `syncRCharge`) |
| `PikachuActions._mark` / `on_bullet_hit` / `_flight` | `applyMark` / `OnBulletHit` / `HandleFlight` | Parity fixed (`syncRCharge` on R cooldown reduction) |
| `PikachuActions._event` / `cast` | `Cast` / `stepContact` / `stepDischarge` | Parity fixed (`self.SkillCooldown`, `syncRCharge`, `ActorsInOrder` stealth AoE on `stepDischarge`) |

## Cross-package callers/callees audit
- `TankActor.Cast` and `TankActor.SkillCooldown` in `server-go/internal/domain/arena/actor.go`: `slot=-1` for R charge regen applies crystal CDR while `slot=10` inter-cast cooldown respects `Charges != nil` via `syncRCharge`.

## Findings
1. Missing `HandlesSlot0Cast`, `IsReady`, `syncRCharge`, `Cooldowns` init in `OnSpawn`, and `ActiveCaster` guard on `emitCD`.
2. `skillCooldown(a, ...)` bypassed crystal CDR on skill casts (`slot`) and R charge regen (`slot=-1`).
3. `areaEnemyTargets` filtered out stealthed enemies in `stepDischarge`, whereas Python `electric_discharge` iterates `self.arena.actors.values()`.

## Tests added / run
- Added `server-go/internal/domain/tanks/pikachu_parity_test.go` (`TestPikachuParityChargesCrystalCDRAndStealthAoE`).
- Executed `go test -race -count=1 -run "Test(Pikachu|Pumpkin|GoldenDiffAll81M6Tanks)" ./internal/domain/tanks/...`.
