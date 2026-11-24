# Parity Review: tank_nightwing

## Function map

| Python (`server/domain/actions/nightwing_actions.py`) | Go (`server-go/internal/domain/tanks/nightwing.go`) | Status |
|---|---|---|
| `NightWingActions.__init__` / `on_spawn` | `NewNightWingBehavior` / `OnSpawn` | Parity fixed (registered deadlines, synced cooldown slots & R charges in `OnSpawn`) |
| `NightWingActions._cooldown` | `CooldownPacket` / `emitCD` / `syncRCharge` | Parity fixed (added `CooldownPacket`, `HandlesSlot0Cast`, `IsReady`, `ActiveCaster` guard, `syncRCharge`) |
| `NightWingActions._resource` / `blocked` / `_speed` / `is_untargetable` | `resource` / `Blocked` / `SpeedOverride` / `IsUntargetable` | Verified match |
| `NightWingActions.remove_buff` / `on_damage` / `block_hit` | `RemoveBuff` / `OnDamage` / `BlockHit` | Verified match |
| `NightWingActions.update` / `interrupt` / `on_control` | `Update` / `Interrupt` / `OnControl` | Parity fixed (`self.SkillCooldown(a, 8000, -1)` + `syncRCharge` on charge regen) |
| `NightWingActions._mark` / `_hit` / `_flight` | `mark` / `stepWound` / `hit` / `HandleFlight` | Verified match |
| `NightWingActions._event` / `cast` | `stepTrace` / `Cast` | Parity fixed (`self.SkillCooldown(a, baseCD, slot)`, `self.SkillCooldown(a, 8000, -1)`, `syncRCharge`) |

## Cross-package callers/callees audit
- `TankActor.Cast` and `TankActor.SkillCooldown` in `server-go/internal/domain/arena/actor.go`: `slot=-1` for R charge regen applies crystal CDR while `slot=10` inter-cast cooldown respects `Charges != nil` via `syncRCharge`.

## Findings
1. Missing `HandlesSlot0Cast`, `IsReady`, `CooldownPacket`, `syncRCharge`, and `ActiveCaster` guard on `emitCD`.
2. `Init` was not called by `arena`; moved `RegisterDeadline` into `OnSpawn` alongside `Cooldowns` slot initialization.
3. `skillCooldown(a, ...)` bypassed crystal CDR on skill casts (`slot`) and R charge regen (`slot=-1`).

## Tests added / run
- Added `server-go/internal/domain/tanks/nightwing_parity_test.go` (`TestNightWingParityCooldownAndRCharges`).
- Executed `go test -race -count=1 -run "Test(Nezha|NightWing|GoldenDiffAll81M6Tanks)" ./internal/domain/tanks/...`.
