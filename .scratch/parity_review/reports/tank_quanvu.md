# Parity Review: tank_quanvu

## Function map

| Python (`server/domain/actions/quanvu_actions.py`, `quanvu_hint.py`) | Go (`server-go/internal/domain/tanks/quanvu.go`) | Status |
|---|---|---|
| `QuanVuActions.__init__` / `_cooldown` | `newQuanVuBehavior` / `OnSpawn` / `CooldownPacket` / `emitCD` / `syncRCharge` | Parity fixed (added `HandlesSlot0Cast`, `CooldownPacket`, `syncRCharge`, `ActiveCaster` guard) |
| `QuanVuActions.damage_bonus` / `on_death` / `on_dash_hit` | `DamageBonus` / `OnDeath` / `OnDashHit` | Verified match |
| `QuanVuActions._space_hit` / `update` | `spaceHit` / `Update` | Parity fixed (`self.SkillCooldown`, `syncRCharge`) |
| `QuanVuActions.cast` | `Cast` | Parity fixed (return `false` on rejected casts, `self.SkillCooldown` for cast & `-1` charge regen, `syncRCharge`) |

## Cross-package callers/callees audit
- `TankActor.Cast` and `TankActor.SkillCooldown` in `server-go/internal/domain/arena/actor.go`: returning `false` on rejected casts prevents spurious cooldowns; `slot=-1` for R charge regen applies crystal CDR.

## Findings
1. `QuanVuBehavior.Cast` returned `true` on rejected casts, causing `TankActor.Cast` to treat rejected casts as valid.
2. Missing `HandlesSlot0Cast`, `CooldownPacket`, `syncRCharge`, and `ActiveCaster` guard on `emitCD`.
3. `skillCooldown(a, ...)` bypassed crystal CDR on skill casts (`slot`) and R charge regen (`slot=-1`).

## Tests added / run
- Added `server-go/internal/domain/tanks/quanvu_parity_test.go` (`TestQuanVuParityChargesAndCrystalCDR`).
- Executed `go test -race -count=1 -run "Test(QuanVu|Saitama|GoldenDiffAll81M6Tanks)" ./internal/domain/tanks/...`.
