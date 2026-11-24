# Parity Review: tank_panda

## Function map

| Python (`server/domain/actions/panda_actions.py`) | Go (`server-go/internal/domain/tanks/panda.go`) | Status |
|---|---|---|
| `PandaActions.__init__` / `_cooldown` | `NewPandaBehavior` / `OnSpawn` / `CooldownPacket` / `emitCD` | Parity fixed (added `HandlesSlot0Cast`, `IsReady`, `CooldownPacket`, `OnSpawn`, `ActiveCaster` guard) |
| `PandaActions.blocked` / `interrupt` / `on_death` | `Blocked` / `Interrupt` / `OnDeath` | Parity fixed (`self.SkillCooldown(a, 20000, 2)`) |
| `PandaActions.on_bullet_hit` / `on_damage` / `_cleanse` / `_space_target` / `_pull` | `OnBulletHit` / `OnDamage` / `cleanse` / `spaceTarget` / `pullTarget` | Verified match |
| `PandaActions._event` / `cast` | `Cast` / `stepRoll` | Parity fixed (`self.SkillCooldown`, `ActorsInOrder` + `IsAreaTargetable` stealth AoE on E/aura/roll) |

## Cross-package callers/callees audit
- `TankActor.Cast` in `server-go/internal/domain/arena/actor.go`: uses `HandlesSlot0Cast()`, `IsReady()`, `CooldownPacket(...)`, and `ActiveCaster`.

## Findings
1. Missing `HandlesSlot0Cast`, `IsReady`, `CooldownPacket`, `OnSpawn` (`Cooldowns` initialization), and `ActiveCaster` guard on `emitCD`.
2. `skillCooldown` / `startSlotCooldown` bypassed crystal CDR on `Cast`, `Interrupt`, and `aura_end`.
3. `areaEnemyTargets` filtered out stealthed enemies in E, Space aura ticks, and R roll, whereas Python `_targets` uses `is_area_targetable()`.

## Tests added / run
- Added `server-go/internal/domain/tanks/panda_parity_test.go` (`TestPandaParityCapabilitiesCrystalCDRAndStealthAoE`).
- Executed `go test -race -count=1 -run "Test(Ox|Panda|GoldenDiffAll81M6Tanks)" ./internal/domain/tanks/...`.
