# Parity Review: `tank_naruto` (TankID 10000044)

- **Python oracle**: [naruto_actions.py](file:///opt/project/BangBang_Offline/server/domain/actions/naruto_actions.py)
- **Go implementation**: [naruto.go](file:///opt/project/BangBang_Offline/server-go/internal/domain/tanks/naruto.go)
- **Parity tests**: [naruto_parity_test.go](file:///opt/project/BangBang_Offline/server-go/internal/domain/tanks/naruto_parity_test.go)

## Function map

| Python (`naruto_actions.py`) | Go (`naruto.go`) | Notes |
| --- | --- | --- |
| `on_spawn` / `_cooldown` | `OnSpawn` / `CooldownPacket` / `syncCooldownSlots` | MP init, regen, buffs `318101`-`318103`, slot sync |
| `_speed` / `blocked` / `interrupt` | `SpeedOverride` / `Blocked` / `Interrupt` / `IsReady` | Space windup root & CDR'd interrupt |
| `_basic_hit` / `_vortex` / `_flight` | `basicHit` / `vortex` / `HandleFlight` / `stepVortex` | 4-shot E pierce & Rasengan vortex |
| `cast` | `HandlesSlot0Cast` / `Cast` | Slots `0`, `1`, `2`, `10` (dash) + CDR |

## Cross-package callers/callees audit

- Checked `arena.TankActor.executeCast` (`HandlesSlot0Cast` & `ActiveCaster` guard).
- Checked `arena.TankActor.IsChannelingOrReady` (`IsReady() bool`).
- Checked `arena.Arena.CooldownPacket` (`CooldownPacket` + `Cooldowns.Get(slot)`).

## Findings

1. **Missing `HandlesSlot0Cast`, `IsReady`, `CooldownPacket`, and `Cooldowns` map sync**:
   - Added `HandlesSlot0Cast() bool`, `IsReady() bool`, `CooldownPacket`, and `syncCooldownSlots(self)` in `OnSpawn`.
2. **Crystal CDR & duplicate cooldown packet guard**:
   - Replaced `skillCooldown(a, ...)` with `self.SkillCooldown(a, baseCD, slot)` in `Interrupt` and `Cast`.
   - Guarded `t.emitCD(a, self, slot, false, nowMS)` in `Cast` with `if a.ActiveCaster != self`.

## Tests added / run

- Added [naruto_parity_test.go](file:///opt/project/BangBang_Offline/server-go/internal/domain/tanks/naruto_parity_test.go) (`TestNarutoBehaviorCapabilitiesAndCrystalCDR`).
- Ran `gofmt -w internal/domain/tanks/naruto*.go internal/domain/tanks/natsu*.go && go test -race -count=1 -run "Test(Naruto|Natsu|GoldenDiffAll81M6Tanks)" ./internal/domain/tanks/...` -> PASS.
