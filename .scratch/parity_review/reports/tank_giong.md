# Parity Review: `tank_giong` (TankID 10000043)

- **Python oracle**: [giong_actions.py](file:///opt/project/BangBang_Offline/server/domain/actions/giong_actions.py)
- **Go implementation**: [giong.go](file:///opt/project/BangBang_Offline/server-go/internal/domain/tanks/giong.go)
- **Parity tests**: [giong_parity_test.go](file:///opt/project/BangBang_Offline/server-go/internal/domain/tanks/giong_parity_test.go)

## Function map

| Python (`giong_actions.py`) | Go (`giong.go`) | Notes |
| --- | --- | --- |
| `on_spawn` | `OnSpawn` | Buff `317101`, `syncCooldownSlots` |
| `blocked` / `interrupt` / `on_target_death` | `Blocked` / `Interrupt` / `OnTargetDeath` / `IsReady` | Windup state & CDR'd interrupt |
| `handle_flight` | `HandleFlight` | Physical / enhanced projectile hit |
| `cast` | `HandlesSlot0Cast` / `Cast` | Slots `0`, `1`, `2`, `10` + CDR |
| `cooldown_packet` | `CooldownPacket` | Cooldown sync packet |

## Cross-package callers/callees audit

- Checked `arena.TankActor.executeCast` / `HandleInput` (`ActiveCaster` guard & `HandlesSlot0Cast` fallback check).
- Checked `arena.TankActor.IsChannelingOrReady` (`IsReady() bool` check).
- Checked `arena.Arena.CooldownPacket` (`CooldownPacketProvider` + `Cooldowns.Get(slot)`).
- Checked `arena.TankActor.SkillCooldown(a, baseCD, slot)` crystal CDR calculation.

## Findings

1. **Missing `HandlesSlot0Cast`, `IsReady`, `CooldownPacket`, and `Cooldowns` map sync**:
   - Added `HandlesSlot0Cast() bool`, `IsReady() bool`, `CooldownPacket`, and `syncCooldownSlots` on `OnSpawn`.
2. **Crystal CDR & duplicate cooldown packet guard**:
   - Replaced `skillCooldown(a, ...)` with `self.SkillCooldown(a, baseCD, slot)` in `Cast` and `Interrupt` (slot 2).
   - Guarded `t.emitCD(a, self, slot)` with `if a.ActiveCaster != self`.

## Tests added / run

- Added [giong_parity_test.go](file:///opt/project/BangBang_Offline/server-go/internal/domain/tanks/giong_parity_test.go) (`TestGiongBehaviorCapabilitiesAndCrystalCDR`).
- Ran `gofmt -w internal/domain/tanks/giong*.go internal/domain/tanks/groot*.go && go test -race -count=1 -run "Test.*Giong|Test.*Groot|TestGoldenDiffAll81M6Tanks" ./internal/domain/tanks/...` -> PASS (`7.959s`).
