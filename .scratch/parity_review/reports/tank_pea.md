# Parity Review: tank_pea

## Function map

| Python (`server/domain/actions/pea_actions.py`) | Go (`server-go/internal/domain/tanks/pea.go`) | Status |
|---|---|---|
| `PeaActions.__init__` / `_cooldown` / `on_spawn` | `newPeaBehavior` / `CooldownPacket` / `emitCD` / `OnSpawn` | Parity fixed (added `HandlesSlot0Cast`, `syncECharge`, `ActiveCaster` guard, `Cooldowns` init) |
| `PeaActions._resource` / `_activity` / `_end_gatling` / `interrupt` | `addMP` / `resetPhoto` / `endGatling` / `Interrupt` | Verified match |
| `PeaActions.update` / `damage` / `on_bullet_hit` | `Update` / `DamageBonus` / `OnBulletHit` | Parity fixed (`self.SkillCooldown(a, 8000, -1)` + `syncECharge`) |
| `PeaActions.clear_hidden_traps` / `_event` / `handle` / `cast` | `ClearHiddenTraps` / `checkTrap` / `HandleInput` / `Cast` | Parity fixed (`self.SkillCooldown` for E/Space/R casts and `-1` for E charge regen, `syncECharge`) |

## Cross-package callers/callees audit
- `TankActor.Cast` and `TankActor.SkillCooldown` in `server-go/internal/domain/arena/actor.go`: `slot=-1` for E charge regen applies crystal CDR while `slot=1` inter-cast cooldown respects `Charges != nil` via `syncECharge`.

## Findings
1. Missing `HandlesSlot0Cast`, `syncECharge`, `Cooldowns` initialization in `OnSpawn`, and `ActiveCaster` guard on `emitCD`.
2. `skillCooldown(a, ...)` bypassed crystal CDR on skill casts (`slot`) and E charge regen (`slot=-1`).

## Tests added / run
- Added `server-go/internal/domain/tanks/pea_parity_test.go` (`TestPeaParityChargesAndCrystalCDR`).
- Executed `go test -race -count=1 -run "Test(Panther|Pea|GoldenDiffAll81M6Tanks)" ./internal/domain/tanks/...`.
