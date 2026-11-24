# Parity Review: tank_sasuke

## Function map

| Python (`server/domain/actions/sasuke_actions.py`) | Go (`server-go/internal/domain/tanks/sasuke.go`) | Status |
|---|---|---|
| `SasukeActions.__init__` / `_cooldown` / `on_spawn` | `NewSasukeBehavior` / `CooldownPacket` / `emitCD` / `OnSpawn` | Parity fixed (added `HandlesSlot0Cast`, `IsReady`, `CooldownPacket`, `Cooldowns` init, `ActiveCaster` guard) |
| `SasukeActions.remove_buff` / `block_hit` / `interrupt` / `update` | `RemoveBuff` / `BlockHit` / `Interrupt` / `Update` | Verified match |
| `SasukeActions._ignite` / `_dot_hit` / `on_bullet_hit` | `ignite` / `dotHit` / `OnBulletHit` | Verified match |
| `SasukeActions._event` / `cast` | `stepSpread` / `stepDash` / `Cast` | Parity fixed (`self.SkillCooldown`, `ActorsInOrder` stealth AoE on spread, dash, arrow hit, Space) |
| `SasukeShadow` | `sasukeShadowBehavior` | Verified match |

## Cross-package callers/callees audit
- `TankActor.Cast` in `server-go/internal/domain/arena/actor.go`: uses `HandlesSlot0Cast()`, `IsReady()`, `CooldownPacket(...)`, and `ActiveCaster`.

## Findings
1. Missing `HandlesSlot0Cast`, `IsReady`, `CooldownPacket`, `Cooldowns` initialization in `OnSpawn`, and `ActiveCaster` guard on `emitCD`.
2. `skillCooldown(a, baseCD)` bypassed crystal CDR (`self.SkillCooldown(a, baseCD, slot)`).
3. `areaEnemyTargets` filtered out stealthed enemies in `stepSpread`, `stepDash`, Space arrow `368320`, and Space activation `368301`.

## Tests added / run
- Added `server-go/internal/domain/tanks/sasuke_parity_test.go` (`TestSasukeParityCapabilitiesCrystalCDRAndStealthAoE`).
- Executed `go test -race -count=1 -run "Test(Sasuke|Scorpion|GoldenDiffAll81M6Tanks)" ./internal/domain/tanks/...`.
