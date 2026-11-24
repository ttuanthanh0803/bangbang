# Parity Review: `tank_hikari` (TankID 10000107)

- **Python oracle**: [hikari_actions.py](file:///opt/project/BangBang_Offline/server/domain/actions/hikari_actions.py)
- **Go implementation**: [hikari.go](file:///opt/project/BangBang_Offline/server-go/internal/domain/tanks/hikari.go)
- **Parity tests**: [hikari_parity_test.go](file:///opt/project/BangBang_Offline/server-go/internal/domain/tanks/hikari_parity_test.go)

## Function map

| Python (`hikari_actions.py`) | Go (`hikari.go`) | Notes |
| --- | --- | --- |
| `on_spawn` / `_cooldown` | `OnSpawn` / `CooldownPacket` / `syncCooldownSlots` | Registers `eNextCharge`, syncs E charges |
| `_speed` / `blocked` / `interrupt` | `SpeedOverride` / `Blocked` / `Interrupt` / `IsReady` | Windup root (`0` speed) & CDR'd interrupt |
| `update` / `_end_temple` | `Update` / `endTemple` | Charge regen & temple end CDR |
| `_flight` / `_pulse` / `_pull` | `HandleFlight` / `pulse` / `pullTarget` | E projectile, Space 3-pulse temple |
| `cast` | `HandlesSlot0Cast` / `Cast` | Slots `0`, `1`, `2`, `10` + CDR |

## Cross-package callers/callees audit

- Checked `arena.TankActor.Speed` (`SpeedOverride(a, self, nowMS)` vs dead `Speed` method).
- Checked `arena.TankActor.executeCast` (`HandlesSlot0Cast` & `ActiveCaster` guard).
- Checked `arena.TankActor.IsChannelingOrReady` (`IsReady() bool`).
- Checked `arena.Arena.CooldownPacket` (`CooldownPacket` + `Cooldowns.Get(slot)` charges).

## Findings

1. **`Speed` instead of `SpeedOverride`**:
   - `hikari.go` defined `Speed(...)` instead of `SpeedOverride(...)`, so Hikari was not rooted (`0` speed) during Space windup (`h.ready != nil`). Replaced with `SpeedOverride`.
2. **Missing `HandlesSlot0Cast`, `IsReady`, and `Cooldowns` charge/slot sync**:
   - Added `HandlesSlot0Cast() bool`, `IsReady() bool`, `syncCooldownSlots`, and `syncECharge` on `OnSpawn`, `Update`, and `Cast`.
3. **Crystal CDR & duplicate cooldown packet guard**:
   - Replaced `skillCooldown(a, ...)` with `self.SkillCooldown(a, baseCD, slot)` in `Interrupt`, `Update`, `endTemple`, and `Cast`.
   - Guarded `h.emitCD(a, self, slot)` in `Cast` with `if a.ActiveCaster != self`.

## Tests added / run

- Added [hikari_parity_test.go](file:///opt/project/BangBang_Offline/server-go/internal/domain/tanks/hikari_parity_test.go) (`TestHikariBehaviorCapabilitiesCrystalCDRAndSpeedOverride`).
- Ran `gofmt -w internal/domain/tanks/hikari*.go internal/domain/tanks/hulk*.go && go test -race -count=1 -run "Test.*Hikari|Test.*Hulk|TestGoldenDiffAll81M6Tanks" ./internal/domain/tanks/...` -> PASS.
