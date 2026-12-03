# Parity Review: `tank_magneto` (TankID 10000097)

- **Python oracle**: [magneto_actions.py](file:///opt/project/BangBang_Offline/server/domain/actions/magneto_actions.py)
- **Go implementation**: [magneto.go](file:///opt/project/BangBang_Offline/server-go/internal/domain/tanks/magneto.go)
- **Parity tests**: [magneto_parity_test.go](file:///opt/project/BangBang_Offline/server-go/internal/domain/tanks/magneto_parity_test.go)

## Function map

| Python (`magneto_actions.py`) | Go (`magneto.go`) | Notes |
| --- | --- | --- |
| `on_spawn` / `_cooldown` | `OnSpawn` / `CooldownPacket` / `syncCooldownSlots` | Buff `372101`, slot sync |
| `_speed` / `blocked` / `interrupt` | `SpeedOverride` / `Blocked` / `Interrupt` / `IsReady` | Windup root (`0` speed) during R ready |
| `_skill_hit` / `_area_targets` | `skillHit` / `areaTargets` | Water wall filtering & passive stacks |
| `cast` | `HandlesSlot0Cast` / `Cast` | Slots `0`, `1` (lift), `2` (global storm), `10` (R) + CDR |

## Cross-package callers/callees audit

- Checked `arena.TankActor.Speed` (`SpeedOverride` vs dead `Speed` method).
- Checked `arena.TankActor.executeCast` (`HandlesSlot0Cast` & `ActiveCaster` guard).
- Checked `arena.TankActor.IsChannelingOrReady` (`IsReady() bool`).
- Checked `arena.TankActor.SkillCooldown(a, baseCD, slot)`.

## Findings

1. **`Speed` instead of `SpeedOverride`**:
   - `magneto.go` defined `Speed(...)` instead of `SpeedOverride(...)`, so Magneto was not rooted during R windup (`m.ready != nil`). Replaced with `SpeedOverride`.
2. **Missing `HandlesSlot0Cast`, `IsReady`, and `Cooldowns` map sync**:
   - Added `HandlesSlot0Cast() bool`, `IsReady() bool`, and `syncCooldownSlots(self)` in `OnSpawn`.
3. **Crystal CDR & duplicate cooldown packet guard**:
   - Replaced `skillCooldown(a, ...)` and raw `FireIntervalMS` with `self.SkillCooldown(a, baseCD, slot)` in `Cast`.
   - Guarded `EncodeCooldown` emission in `Cast` with `if a.ActiveCaster != self`.

## Tests added / run

- Added [magneto_parity_test.go](file:///opt/project/BangBang_Offline/server-go/internal/domain/tanks/magneto_parity_test.go) (`TestMagnetoBehaviorCapabilitiesCrystalCDRAndSpeedOverride`).
- Ran `gofmt -w internal/domain/tanks/magneto*.go internal/domain/tanks/medusa*.go && go test -race -count=1 -run "Test(Magneto|Medusa|GoldenDiffAll81M6Tanks)" ./internal/domain/tanks/...` -> PASS.
