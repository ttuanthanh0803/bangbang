# Parity Review: `tank_natsu` (TankID 10000090)

- **Python oracle**: [natsu_actions.py](file:///opt/project/BangBang_Offline/server/domain/actions/natsu_actions.py)
- **Go implementation**: [natsu.go](file:///opt/project/BangBang_Offline/server-go/internal/domain/tanks/natsu.go)
- **Parity tests**: [natsu_parity_test.go](file:///opt/project/BangBang_Offline/server-go/internal/domain/tanks/natsu_parity_test.go)

## Function map

| Python (`natsu_actions.py`) | Go (`natsu.go`) | Notes |
| --- | --- | --- |
| `on_spawn` / `_cooldown` | `OnSpawn` / `CooldownPacket` / `syncCooldownSlots` | Buff `365101`, slot sync |
| `blocked` / `_speed` / `interrupt` | `Blocked` / `SpeedOverride` / `Interrupt` / `IsReady` | Ready/dash root (`0` speed) & interrupt |
| `_passive` / `remove_buff` | `passive` / `RemoveBuff` | 3-stack 6s CDR & enhanced slots `365501`/`365601` |
| `cast` | `HandlesSlot0Cast` / `Cast` | Slots `0`, `1` (flame), `2` (aura), `10` (dash) + CDR |

## Cross-package callers/callees audit

- Checked `arena.TankActor.Speed` (`SpeedOverride` vs dead `Speed` method).
- Checked `arena.TankActor.executeCast` (`HandlesSlot0Cast` & `ActiveCaster` guard).
- Checked `arena.TankActor.IsChannelingOrReady` (`IsReady() bool`).
- Checked `arena.TankActor.SkillCooldown(a, baseCD, slot)`.

## Findings

1. **`Speed` instead of `SpeedOverride`**:
   - `natsu.go` defined `Speed(...)` instead of `SpeedOverride(...)`, so Natsu was not rooted during `ready` or `dash`. Replaced with `SpeedOverride`.
2. **Missing `HandlesSlot0Cast`, `IsReady`, and `Cooldowns` map sync**:
   - Added `HandlesSlot0Cast() bool`, `IsReady() bool`, and `syncCooldownSlots(self)` in `OnSpawn`.
3. **Crystal CDR & duplicate cooldown packet guard**:
   - Replaced `skillCooldown(a, baseCD)` with `self.SkillCooldown(a, baseCD, slot)` in `Cast`.
   - Guarded `n.emitCD(a, self, slot, false, nowMS)` in `Cast` with `if a.ActiveCaster != self`.

## Tests added / run

- Added [natsu_parity_test.go](file:///opt/project/BangBang_Offline/server-go/internal/domain/tanks/natsu_parity_test.go) (`TestNatsuBehaviorCapabilitiesCrystalCDRAndSpeedOverride`).
- Ran `gofmt -w internal/domain/tanks/naruto*.go internal/domain/tanks/natsu*.go && go test -race -count=1 -run "Test(Naruto|Natsu|GoldenDiffAll81M6Tanks)" ./internal/domain/tanks/...` -> PASS.
