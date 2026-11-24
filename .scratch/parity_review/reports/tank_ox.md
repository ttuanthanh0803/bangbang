# Parity Review: tank_ox

## Function map

| Python (`server/domain/actions/ox_actions.py`) | Go (`server-go/internal/domain/tanks/ox.go`) | Status |
|---|---|---|
| `OxActions.__init__` / `on_spawn` | `NewOxBehavior` / `OnSpawn` | Parity fixed (registered `rNextCharge` deadline & synced R charges in `OnSpawn`) |
| `OxActions._cooldown` | `CooldownPacket` / `emitCD` / `syncRCharge` | Parity fixed (added `HandlesSlot0Cast`, `IsReady`, `CooldownPacket`, `syncRCharge`, `ActiveCaster` guard) |
| `OxActions.attr_bonus` / `_cry` / `on_damage` | `AttrBonus` / `cry` / `OnDamage` | Parity fixed (`ActorsInOrder` + `IsAreaTargetable` stealth AoE in `cry`) |
| `OxActions._speed` / `blocked` / `_finish_dash` / `interrupt` | `SpeedOverride` / `Blocked` / `finishDash` / `Interrupt` | Parity fixed (`self.SkillCooldown(a, 5000, slot)`) |
| `OxActions.update` / `_dash_tick` | `Update` / `stepDash` | Parity fixed (`self.SkillCooldown(a, 6000, -1)` + `syncRCharge`) |
| `OxActions._event` / `cast` | `Cast` | Parity fixed (`self.SkillCooldown`, `syncRCharge`, `ActorsInOrder` + `IsAreaTargetable` stealth AoE on Space/R) |

## Cross-package callers/callees audit
- `TankActor.Cast` and `TankActor.SkillCooldown` in `server-go/internal/domain/arena/actor.go`: `slot=-1` for R charge regen applies crystal CDR while `slot=10` inter-cast cooldown respects `Charges != nil` via `syncRCharge`.

## Findings
1. `Init` was not called by `arena`; moved `RegisterDeadline(&t.rNextCharge)` into `OnSpawn`.
2. Missing `HandlesSlot0Cast`, `IsReady`, `CooldownPacket`, `syncRCharge`, and `ActiveCaster` guard on `emitCD`.
3. `skillCooldown(a, ...)` bypassed crystal CDR on skill casts and R charge regen (`slot=-1`).
4. `areaEnemyTargets` filtered out stealthed enemies in `cry`, Space strip, and R AoE, whereas Python `_enemies` uses `is_area_targetable()`.

## Tests added / run
- Added `server-go/internal/domain/tanks/ox_parity_test.go` (`TestOxParityChargesCrystalCDRAndStealthAoE`).
- Executed `go test -race -count=1 -run "Test(Ox|Panda|GoldenDiffAll81M6Tanks)" ./internal/domain/tanks/...`.
