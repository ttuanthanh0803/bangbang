# Parity Review: `tank_kakashi` (TankID 10000055)

- **Python oracle**: [kakashi_actions.py](file:///opt/project/BangBang_Offline/server/domain/actions/kakashi_actions.py)
- **Go implementation**: [kakashi.go](file:///opt/project/BangBang_Offline/server-go/internal/domain/tanks/kakashi.go)
- **Parity tests**: [kakashi_parity_test.go](file:///opt/project/BangBang_Offline/server-go/internal/domain/tanks/kakashi_parity_test.go)

## Function map

| Python (`kakashi_actions.py`) | Go (`kakashi.go`) | Notes |
| --- | --- | --- |
| `on_spawn` / `_cooldown` | `OnSpawn` / `CooldownPacket` / `syncCooldownSlots` | Registers `passiveReadyAt`, MP `150`, slot sync |
| `_speed` / `blocked` / `is_untargetable` | `SpeedOverride` / `Blocked` / `IsUntargetable` / `IsReady` | Root during `ready`/`dash`/`vanish` + borrowed donor |
| `damage` / `_substitute` / `prevent_lethal_hit` | `DamageBonus` / `OnDamageDealt` / `substitute` | Passive stacks & wood substitute `20003` |
| `cast` / `cast_borrowed` | `HandlesSlot0Cast` / `Cast` / `castBorrowed` | Slots `0`, `1` (borrow), `2` (Kamui), `10` (dash) + CDR |

## Cross-package callers/callees audit

- Checked `arena.TankActor.Speed` (`SpeedOverride` vs dead `Speed` method).
- Checked `arena.TankActor.executeCast` (`HandlesSlot0Cast` & `ActiveCaster` guard).
- Checked `arena.TankActor.IsChannelingOrReady` (`IsReady() bool`).
- Checked `arena.TankActor.SkillCooldown(a, baseCD, slot)`.

## Findings

1. **`Speed` instead of `SpeedOverride`**:
   - `kakashi.go` defined `Speed(...)` instead of `SpeedOverride(...)`, so Kakashi was not rooted during `ready`, `dash`, or `vanish`. Replaced with `SpeedOverride` (also forwarding donor `SpeedOverride`).
2. **Missing `HandlesSlot0Cast`, `IsReady`, and `Cooldowns` map sync**:
   - Added `HandlesSlot0Cast() bool`, `IsReady() bool`, and `syncCooldownSlots(self)` in `OnSpawn`.
3. **Crystal CDR & duplicate cooldown packet guard**:
   - Replaced `skillCooldown(a, ...)` and raw `FireIntervalMS` with `self.SkillCooldown(a, baseCD, slot)` in `castBorrowed` and `Cast`.
   - Guarded `k.emitCD(a, self, ..., false)` in `Cast` with `if a.ActiveCaster != self`.

## Tests added / run

- Verified existing [kakashi_parity_test.go](file:///opt/project/BangBang_Offline/server-go/internal/domain/tanks/kakashi_parity_test.go).
- Ran `gofmt -w internal/domain/tanks/kakashi*.go internal/domain/tanks/kaneki*.go && go test -race -count=1 -run "Test.*Kakashi|Test.*Kaneki|TestGoldenDiffAll81M6Tanks" ./internal/domain/tanks/...` -> PASS.
