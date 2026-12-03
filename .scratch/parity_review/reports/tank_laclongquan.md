# Parity Review: `tank_laclongquan` (TankID 10000094)

- **Python oracle**: [laclongquan_actions.py](file:///opt/project/BangBang_Offline/server/domain/actions/laclongquan_actions.py)
- **Go implementation**: [laclongquan.go](file:///opt/project/BangBang_Offline/server-go/internal/domain/tanks/laclongquan.go)
- **Parity tests**: [laclongquan_parity_test.go](file:///opt/project/BangBang_Offline/server-go/internal/domain/tanks/laclongquan_parity_test.go)

## Function map

| Python (`laclongquan_actions.py`) | Go (`laclongquan.go`) | Notes |
| --- | --- | --- |
| `on_spawn` / `_cooldown` | `OnSpawn` / `CooldownPacket` / `syncCooldownSlots` | Registers `eSecondUntil`, `eGapUntil`, `passiveReadyAt`, syncs slots |
| `attr_bonus` / `blocked` / `interrupt` | `AttrBonus` / `Blocked` / `Interrupt` | AP reduction stacks & form death CDR |
| `on_shield_break` / `_water_hit` | `OnShieldBreak` / `HandleFlight` | Water wall filtering & form healing stacks |
| `cast` | `HandlesSlot0Cast` / `Cast` | Slots `0`, `1` (2-step dash), `2` (form/wave), `10` + CDR |

## Cross-package callers/callees audit

- Checked `arena.Arena.AddActor` (`OnSpawn` vs dead `Init` for deadline registration).
- Checked `arena.TankActor.executeCast` (`HandlesSlot0Cast` & `ActiveCaster` guard).
- Checked `arena.Arena.CooldownPacket` (`CooldownPacket` + `Cooldowns.Get(slot)`).

## Findings

1. **Dead `Init` method**:
   - Moved `a.RegisterDeadline(&t.eSecondUntil, &t.eGapUntil, &t.passiveReadyAt)` from unused `Init` into `OnSpawn`.
2. **Missing `HandlesSlot0Cast`, `CooldownPacket`, and `Cooldowns` map sync**:
   - Added `HandlesSlot0Cast() bool`, `CooldownPacket`, and `syncCooldownSlots(self)` in `OnSpawn`.
3. **Crystal CDR & duplicate cooldown packet guard**:
   - Replaced `skillCooldown(a, ...)` and raw `FireIntervalMS` with `self.SkillCooldown(a, baseCD, slot)` in `Interrupt` and `Cast`.
   - Guarded slot `0` `t.emitCD(a, self, 0, false, nowMS)` with `if a.ActiveCaster != self`.

## Tests added / run

- Added [laclongquan_parity_test.go](file:///opt/project/BangBang_Offline/server-go/internal/domain/tanks/laclongquan_parity_test.go) (`TestLacLongQuanBehaviorCapabilitiesAndCrystalCDR`).
- Ran `gofmt -w internal/domain/tanks/laclongquan*.go internal/domain/tanks/legolas*.go && go test -race -count=1 -run "Test(LacLongQuan|Legolas|GoldenDiffAll81M6Tanks)" ./internal/domain/tanks/...` -> PASS.
