# Parity Review: tank_simayi

## Function map

| Python (`server/domain/actions/simayi_actions.py`) | Go (`server-go/internal/domain/tanks/simayi.go`) | Status |
|---|---|---|
| `SimayiActions.__init__` / `_cooldown` / `on_spawn` | `newSimayiBehavior` / `CooldownPacket` / `emitCD` / `OnSpawn` | Parity fixed (added `HandlesSlot0Cast`, `syncCharges`, `ActiveCaster` guard) |
| `SimayiActions.update` / `_reduce` | `Update` / `reduce` | Parity fixed (`self.SkillCooldown(a, period, -1)` + `syncCharges`) |
| `SimayiActions._new_orb` / `_hit` / `_flight` | `newOrb` / `hit` / `HandleFlight` | Parity fixed (`ActorsInOrder` stealth AoE on orb expire) |
| `SimayiActions.cast` | `Cast` / `fireVolley` / `queueOrbPush` | Parity fixed (`self.SkillCooldown`, `syncCharges`, `ActorsInOrder` stealth AoE on E orb create & R cone) |
| `SimaOrb` | `simaOrbBehavior` | Verified match |

## Cross-package callers/callees audit
- `TankActor.Cast` and `TankActor.SkillCooldown` in `server-go/internal/domain/arena/actor.go`: `slot=-1` for E/R charge regen applies crystal CDR while `slot=1, 10` inter-cast cooldowns respect `Charges != nil` via `syncCharges`.

## Findings
1. Missing `HandlesSlot0Cast`, `syncCharges`, `Cooldowns` initialization in `OnSpawn`, and `ActiveCaster` guard on `emitCD`.
2. `skillCooldown(a, ...)` bypassed crystal CDR on skill casts (`slot`) and E/R charge regen (`slot=-1`).
3. `areaEnemyTargets` / `coneEnemyTargets` filtered out stealthed enemies in orb expire, E orb creation, and R cone.

## Tests added / run
- Added `server-go/internal/domain/tanks/simayi_parity_test.go` (`TestSimayiParityChargesCrystalCDRAndStealthAoE`).
- Executed `go test -race -count=1 -run "Test(Shadowblade|Simayi|GoldenDiffAll81M6Tanks)" ./internal/domain/tanks/...`.
