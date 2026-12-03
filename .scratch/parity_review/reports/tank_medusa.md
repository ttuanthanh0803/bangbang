# Parity Review: `tank_medusa` (TankID 10000058)

- **Python oracle**: [medusa_actions.py](file:///opt/project/BangBang_Offline/server/domain/actions/medusa_actions.py)
- **Go implementation**: [medusa.go](file:///opt/project/BangBang_Offline/server-go/internal/domain/tanks/medusa.go)
- **Parity tests**: [medusa_parity_test.go](file:///opt/project/BangBang_Offline/server-go/internal/domain/tanks/medusa_parity_test.go)

## Function map

| Python (`medusa_actions.py`) | Go (`medusa.go`) | Notes |
| --- | --- | --- |
| `on_spawn` / `_cooldown` | `OnSpawn` / `CooldownPacket` / `syncCooldownSlots` | MP init, regen, syncs E charges (`Maximum: 2`) |
| `_speed` / `blocked` / `_end_channel` | `SpeedOverride` / `Blocked` / `endChannel` / `IsReady` | Windup root (`0` speed) & CDR'd channel end |
| `_curse` / `on_bullet_hit` / `_flight` | `curse` / `OnBulletHit` / `HandleFlight` | Petrification stacks, E bounce, Space snakes |
| `cast` | `HandlesSlot0Cast` / `Cast` | Slots `0`, `1` (2-charge), `2` (channel), `10` (live cone) |

## Cross-package callers/callees audit

- Checked `arena.TankActor.Speed` (`SpeedOverride` vs dead `Speed` method).
- Checked `arena.TankActor.executeCast` (`HandlesSlot0Cast` & `ActiveCaster` guard).
- Checked `arena.TankActor.IsChannelingOrReady` (`IsReady() bool`).
- Checked `arena.Arena.ActorsInOrder()` vs `coneEnemyTargets` for R gaze stealth parity.

## Findings

1. **`Speed` instead of `SpeedOverride`**:
   - `medusa.go` defined `Speed(...)` instead of `SpeedOverride(...)`, so Medusa was not rooted during R gaze windup (`m.ready != nil`). Replaced with `SpeedOverride`.
2. **Stealth AoE target filtering in R gaze**:
   - Python `medusa_gaze` (`medusa_actions.py:278`) iterates `actors.values()` without `IsAreaTargetable` filtering. Replaced `coneEnemyTargets` with live `ActorsInOrder()` + `geometry.InCone`.
3. **Missing `HandlesSlot0Cast`, `IsReady`, and `Cooldowns` charge/slot sync**:
   - Added `HandlesSlot0Cast() bool`, `IsReady() bool`, `syncCooldownSlots`, and `syncECharge` (`Maximum: 2`) on `OnSpawn`, `Update`, `OnBulletHit`, and `Cast`.
4. **Crystal CDR & duplicate cooldown packet guard**:
   - Replaced `skillCooldown(a, ...)` with `self.SkillCooldown(a, baseCD, slot)` in `endChannel` and `Cast`, and `self.SkillCooldown(a, 8000, -1)` for E charge regeneration.
   - Guarded `m.emitCD(a, self, slot)` in `Cast` with `if a.ActiveCaster != self`.

## Tests added / run

- Added [medusa_parity_test.go](file:///opt/project/BangBang_Offline/server-go/internal/domain/tanks/medusa_parity_test.go) (`TestMedusaBehaviorCapabilitiesCrystalCDRSpeedOverrideAndStealthGaze`).
- Ran `gofmt -w internal/domain/tanks/magneto*.go internal/domain/tanks/medusa*.go && go test -race -count=1 -run "Test(Magneto|Medusa|GoldenDiffAll81M6Tanks)" ./internal/domain/tanks/...` -> PASS.
