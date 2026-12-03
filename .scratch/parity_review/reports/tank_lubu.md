# Parity Review: `tank_lubu` (TankID 10000075)

- **Python oracle**: [lubu_actions.py](file:///opt/project/BangBang_Offline/server/domain/actions/lubu_actions.py)
- **Go implementation**: [lubu.go](file:///opt/project/BangBang_Offline/server-go/internal/domain/tanks/lubu.go)
- **Parity tests**: [lubu_parity_test.go](file:///opt/project/BangBang_Offline/server-go/internal/domain/tanks/lubu_parity_test.go)

## Function map

| Python (`lubu_actions.py`) | Go (`lubu.go`) | Notes |
| --- | --- | --- |
| `on_spawn` / `_cooldown` | `OnSpawn` / `CooldownPacket` / `syncCooldownSlots` | MP init, regen, buff `349101`, slot sync |
| `_speed` / `blocked` / `interrupt` | `SpeedOverride` / `Blocked` / `Interrupt` / `IsReady` | Ready/Space untargetable & root |
| `_flight` / `_r_hit` | `HandleFlight` | Basic/empowered AoE & R pierce MP gain |
| `cast` | `HandlesSlot0Cast` / `Cast` | Slots `0`, `1` (recast `349211`), `2`, `10` + CDR |

## Cross-package callers/callees audit

- Checked `arena.TankActor.executeCast` (`HandlesSlot0Cast` & `ActiveCaster` guard).
- Checked `arena.TankActor.IsChannelingOrReady` (`IsReady() bool`).
- Checked `arena.Arena.CooldownPacket` (`CooldownPacket` + `Cooldowns.Get(slot)`).

## Findings

1. **Missing `HandlesSlot0Cast`, `IsReady`, `CooldownPacket`, and `Cooldowns` map sync**:
   - Added `HandlesSlot0Cast() bool`, `IsReady() bool`, `CooldownPacket`, and `syncCooldownSlots(self)` in `OnSpawn`.
2. **Crystal CDR & duplicate cooldown packet guard**:
   - Replaced `skillCooldown(a, baseCD)` with `self.SkillCooldown(a, baseCD, slot)` in `Cast`.
   - Guarded `t.emitCD(a, self, slot, false, nowMS)` in `Cast` with `if a.ActiveCaster != self`.

## Tests added / run

- Added [lubu_parity_test.go](file:///opt/project/BangBang_Offline/server-go/internal/domain/tanks/lubu_parity_test.go) (`TestLuBuBehaviorCapabilitiesAndCrystalCDR`).
- Ran `gofmt -w internal/domain/tanks/lubu*.go internal/domain/tanks/luffy*.go && go test -race -count=1 -run "Test(LuBu|Luffy|GoldenDiffAll81M6Tanks)" ./internal/domain/tanks/...` -> PASS.
