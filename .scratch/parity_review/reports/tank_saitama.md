# Parity Review: tank_saitama

## Function map

| Python (`server/domain/actions/saitama_actions.py`) | Go (`server-go/internal/domain/tanks/saitama.go`) | Status |
|---|---|---|
| `SaitamaActions.__init__` / `_cooldown` / `on_spawn` | `NewSaitamaBehavior` / `CooldownPacket` / `emitCD` / `OnSpawn` | Parity fixed (registered `procClocks` & initialized `Cooldowns` in `OnSpawn`, added `HandlesSlot0Cast`, `IsReady`, `CooldownPacket`, `ActiveCaster` guard) |
| `SaitamaActions._speed` / `blocked` / `cc_immune` / `_stack` / `damage` / `on_damage` | `SpeedOverride` / `Blocked` / `CCImmune` / `stack` / `deal` / `OnDamage` | Verified match |
| `SaitamaActions.interrupt` / `update` / `_push` / `_release` | `Interrupt` / `Update` / `push` / `release` | Parity fixed (`ActorsInOrder` stealth AoE in `release`) |
| `SaitamaActions._event` / `cast` | `stepDash` / `Cast` | Parity fixed (`self.SkillCooldown`, `ActorsInOrder` stealth AoE on dash impact & R cone) |

## Cross-package callers/callees audit
- `TankActor.Cast` in `server-go/internal/domain/arena/actor.go`: uses `HandlesSlot0Cast()`, `IsReady()`, `CooldownPacket(...)`, and `ActiveCaster`.

## Findings
1. `Init` was not called by `arena`; moved `RegisterDeadline(&t.procClocks[0], &t.procClocks[1])` into `OnSpawn`.
2. Missing `HandlesSlot0Cast`, `IsReady`, `CooldownPacket`, `Cooldowns` initialization in `OnSpawn`, and `ActiveCaster` guard on `emitCD`.
3. `skillCooldown(a, baseCD)` bypassed crystal CDR (`self.SkillCooldown(a, baseCD, slot)`).
4. `areaEnemyTargets` filtered out stealthed enemies in `release`, `stepDash` impact AoE, and R cone.

## Tests added / run
- Added `server-go/internal/domain/tanks/saitama_parity_test.go` (`TestSaitamaParityCapabilitiesCrystalCDRAndStealthAoE`).
- Executed `go test -race -count=1 -run "Test(QuanVu|Saitama|GoldenDiffAll81M6Tanks)" ./internal/domain/tanks/...`.
