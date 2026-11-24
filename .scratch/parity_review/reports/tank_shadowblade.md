# Parity Review: tank_shadowblade

## Function map

| Python (`server/domain/actions/shadowblade_actions.py`) | Go (`server-go/internal/domain/tanks/shadowblade.go`) | Status |
|---|---|---|
| `ShadowbladeActions.__init__` / `_cooldown` / `on_spawn` | `NewShadowbladeBehavior` / `CooldownPacket` / `emitCD` / `OnSpawn` | Parity fixed (registered `eNextCharge` & synced E charges in `OnSpawn`, added `HandlesSlot0Cast`, `IsReady`, `CooldownPacket`, `ActiveCaster` guard) |
| `ShadowbladeActions.update` / `on_target_death` | `Update` / `OnTargetDeath` | Parity fixed (`self.SkillCooldown(a, 8000, -1)` + `syncECharge`) |
| `ShadowbladeActions._bounce_hit` / `_field` / `_arrive` | `bounceHit` / `stepField` | Parity fixed (`ActorsInOrder` stealth AoE on bounce AoE, field ticks, arrive) |
| `ShadowbladeActions.cast` | `Cast` | Parity fixed (`self.SkillCooldown`, `syncECharge`, `ActorsInOrder` stealth AoE on R & Space arrive) |

## Cross-package callers/callees audit
- `TankActor.Cast` and `TankActor.SkillCooldown` in `server-go/internal/domain/arena/actor.go`: `slot=-1` for E charge regen applies crystal CDR while `slot=1` inter-cast cooldown respects `Charges != nil` via `syncECharge`.

## Findings
1. `Init` was not called by `arena`; moved `RegisterDeadline(&t.eNextCharge)` into `OnSpawn`.
2. Missing `HandlesSlot0Cast`, `IsReady`, `CooldownPacket`, `syncECharge`, and `ActiveCaster` guard on `emitCD`.
3. `skillCooldown(a, ...)` bypassed crystal CDR on skill casts (`slot`) and E charge regen (`slot=-1`).
4. `areaEnemyTargets` filtered out stealthed enemies in `bounceHit`, `stepField`, `_arrive`, and R activation.

## Tests added / run
- Added `server-go/internal/domain/tanks/shadowblade_parity_test.go` (`TestShadowbladeParityChargesCrystalCDRAndStealthAoE`).
- Executed `go test -race -count=1 -run "Test(Shadowblade|Simayi|GoldenDiffAll81M6Tanks)" ./internal/domain/tanks/...`.
