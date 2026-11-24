# Parity Review: `tank_mermaid` (TankID 10000065)

- **Python oracle**: [mermaid_actions.py](file:///opt/project/BangBang_Offline/server/domain/actions/mermaid_actions.py)
- **Go implementation**: [mermaid.go](file:///opt/project/BangBang_Offline/server-go/internal/domain/tanks/mermaid.go)
- **Parity tests**: [mermaid_parity_test.go](file:///opt/project/BangBang_Offline/server-go/internal/domain/tanks/mermaid_parity_test.go)

## Function map

| Python (`mermaid_actions.py`) | Go (`mermaid.go`) | Notes |
| --- | --- | --- |
| `on_spawn` / `_cooldown` | `OnSpawn` / `CooldownPacket` / `syncCooldownSlots` | Buff `340101`, slot sync |
| `blocked` / `_speed` / `interrupt` | `Blocked` / `SpeedOverride` / `Interrupt` / `IsReady` | Space windup root & interrupt |
| `_hit` / `_burst` / `_flight` | `hit` / `burst` / `HandleFlight` | Mark proc, R burst CDR/shield, Space piercing wave |
| `cast` | `HandlesSlot0Cast` / `Cast` | Slots `0`, `1` (geyser), `2` (wave), `10` + CDR |

## Cross-package callers/callees audit

- Checked `arena.TankActor.executeCast` (`HandlesSlot0Cast` & `ActiveCaster` guard).
- Checked `arena.TankActor.IsChannelingOrReady` (`IsReady() bool`).
- Checked `arena.Arena.CooldownPacket` (`CooldownPacket` + `Cooldowns.Get(slot)`).

## Findings

1. **Missing `HandlesSlot0Cast`, `IsReady`, `CooldownPacket`, and `Cooldowns` map sync**:
   - Added `HandlesSlot0Cast() bool`, `IsReady() bool`, `CooldownPacket`, and `syncCooldownSlots(self)` in `OnSpawn`.
2. **Crystal CDR & duplicate cooldown packet guard**:
   - Replaced `skillCooldown(a, baseCD)` with `self.SkillCooldown(a, baseCD, slot)` in `Cast`.
   - Guarded `t.emitCD(a, self, slot)` in `Cast` with `if a.ActiveCaster != self`.

## Tests added / run

- Added [mermaid_parity_test.go](file:///opt/project/BangBang_Offline/server-go/internal/domain/tanks/mermaid_parity_test.go) (`TestMermaidBehaviorCapabilitiesAndCrystalCDR`).
- Ran `gofmt -w internal/domain/tanks/mermaid*.go internal/domain/tanks/mikasa*.go && go test -race -count=1 -run "Test(Mermaid|Mikasa|GoldenDiffAll81M6Tanks)" ./internal/domain/tanks/...` -> PASS.
