# Parity Review: tank_optimus

## Function map

| Python (`server/domain/actions/optimus_actions.py`) | Go (`server-go/internal/domain/tanks/optimus.go`) | Status |
|---|---|---|
| `OptimusActions.__init__` / `on_spawn` | `NewOptimusBehavior` / `OnSpawn` | Parity fixed (synced cooldown slots in `OnSpawn`) |
| `OptimusActions._cooldown` | `CooldownPacket` / `emitCD` | Parity fixed (added `HandlesSlot0Cast`, `CooldownPacket`, `ActiveCaster` guard) |
| `OptimusActions._resource` / `attr_bonus` / `_speed` | `resource` / `AttrBonus` / `Speed` | Verified match |
| `OptimusActions._hit` / `_flight` | `hit` / `HandleFlight` | Verified match |
| `OptimusActions._end_form` / `interrupt` | `endForm` / `Interrupt` | Parity fixed (`self.SkillCooldown(a, 25000, 2)`) |
| `OptimusActions._sword_area` / `_event` / `cast` | `swordArea` / `Cast` / `stepSwordArea` / `stepDash` | Parity fixed (`self.SkillCooldown`, `ActorsInOrder` stealth AoE on melee cone, sword land, form cast) |

## Cross-package callers/callees audit
- `TankActor.Speed` in `server-go/internal/domain/arena/actor.go`: calls `Behavior.Speed(a, t, speed, nowMS)` when `SpeedOverride` is not active, so `OptimusBehavior.Speed` is active.
- `arena.Arena.ActorsInOrder()` used for melee cone, sword land, and form activation AoE to match Python `enemies(self, area=True)` (includes stealthed enemies).

## Findings
1. Missing `HandlesSlot0Cast`, `CooldownPacket`, `Cooldowns` initialization in `OnSpawn`, and `ActiveCaster` guard on `emitCD`.
2. `skillCooldown(a, ...)` bypassed crystal CDR on `Cast` and `endForm`.
3. `coneEnemyTargets` and `areaEnemyTargets` filtered out stealthed enemies in melee form swings, sword landing, and form activation.

## Tests added / run
- Added `server-go/internal/domain/tanks/optimus_parity_test.go` (`TestOptimusParityCooldownAndStealthAoE`).
- Executed `go test -race -count=1 -run "Test(Noel|Optimus|GoldenDiffAll81M6Tanks)" ./internal/domain/tanks/...`.
