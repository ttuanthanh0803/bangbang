# Parity Review: tank_pegasus

## Function map

| Python (`server/domain/actions/pegasus_actions.py`) | Go (`server-go/internal/domain/tanks/pegasus.go`) | Status |
|---|---|---|
| `PegasusActions.__init__` / `on_spawn` | `NewPegasusBehavior` / `OnSpawn` | Parity fixed (registered `rNextCharge` deadline & synced R charges in `OnSpawn`) |
| `PegasusActions._cooldown` | `CooldownPacket` / `emitCD` / `syncRCharge` | Parity fixed (added `HandlesSlot0Cast`, `IsReady`, `CooldownPacket`, `syncRCharge`, `ActiveCaster` guard) |
| `PegasusActions._ward` / `remove_buff` / `on_combat` / `block_hit` | `ward` / `RemoveBuff` / `OnCombat` / `OnDamageDealt` / `BlockHit` | Verified match |
| `PegasusActions._appear` / `interrupt` / `update` / `on_target_death` | `appear` / `Interrupt` / `Update` / `OnTargetDeath` | Parity fixed (`self.SkillCooldown`, `syncRCharge`, `ActorsInOrder` stealth AoE on `pegasus_impact`) |
| `PegasusActions._flight` / `cast` | `HandleFlight` / `Cast` | Parity fixed (`self.SkillCooldown` for cast & `-1` charge regen, `syncRCharge`) |

## Cross-package callers/callees audit
- `TankActor.Cast` and `TankActor.SkillCooldown` in `server-go/internal/domain/arena/actor.go`: `slot=-1` for R charge regen applies crystal CDR while `slot=10` inter-cast cooldown respects `Charges != nil` via `syncRCharge`.

## Findings
1. `Init` was not called by `arena`; moved `RegisterDeadline(&t.rNextCharge)` into `OnSpawn`.
2. Missing `HandlesSlot0Cast`, `IsReady`, `CooldownPacket`, `syncRCharge`, and `ActiveCaster` guard on `emitCD`.
3. `skillCooldown(a, ...)` bypassed crystal CDR on skill casts (`slot`) and R charge regen (`slot=-1`).
4. `areaEnemyTargets` filtered out stealthed enemies in `pegasus_impact` (`appear`), whereas Python iterates `self.arena.actors.values()`.

## Tests added / run
- Added `server-go/internal/domain/tanks/pegasus_parity_test.go` (`TestPegasusParityChargesAndCrystalCDR`).
- Executed `go test -race -count=1 -run "Test(Pegasus|Phoenix|GoldenDiffAll81M6Tanks)" ./internal/domain/tanks/...`.
