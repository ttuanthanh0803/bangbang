# Parity Review: `tank_ichigo` (TankID 10000064)

- **Python oracle**: [ichigo_actions.py](file:///opt/project/BangBang_Offline/server/domain/actions/ichigo_actions.py)
- **Go implementation**: [ichigo.go](file:///opt/project/BangBang_Offline/server-go/internal/domain/tanks/ichigo.go)
- **Parity tests**: [ichigo_parity_test.go](file:///opt/project/BangBang_Offline/server-go/internal/domain/tanks/ichigo_parity_test.go)

## Function map

| Python (`ichigo_actions.py`) | Go (`ichigo.go`) | Notes |
| --- | --- | --- |
| `__init__` / `on_spawn` / `_cooldown` | `OnSpawn` / `CooldownPacket` / `syncCooldownSlots` | Registers `eNextCharge`, `nextStackAt`, syncs E charges |
| `update` / `interrupt` / `_end_vanish` | `Update` / `Interrupt` / `endVanish` / `IsReady` | Charge regen & Bankai vanish state |
| `_flight` / `_blade` / `_enhanced` | `HandleFlight` / `enhanced` | Piercing blades & `339121` tip strip |
| `cast` | `HandlesSlot0Cast` / `Cast` | Slots `0`, `1` (3-charge), `2` (Bankai/339306), `10` + CDR |

## Cross-package callers/callees audit

- Checked `arena.Arena.AddActor` (`OnSpawn` vs dead `Init` for deadline registration).
- Checked `arena.TankActor.executeCast` (`HandlesSlot0Cast` & `ActiveCaster` guard).
- Checked `arena.TankActor.IsChannelingOrReady` (`IsReady() bool`).
- Checked `arena.TankActor.SkillCooldown` (charge-skill slot `1` vs charge regen `slot=-1`).

## Findings

1. **Dead `Init` method**:
   - Moved `a.RegisterDeadline(&t.eNextCharge, &t.nextStackAt)` from unused `Init` into `OnSpawn`.
2. **Missing `HandlesSlot0Cast`, `IsReady`, `CooldownPacket`, and `Cooldowns` charge/slot sync**:
   - Added `HandlesSlot0Cast() bool`, `IsReady() bool`, `CooldownPacket`, `syncCooldownSlots`, and `syncECharge` (`Maximum: 3`).
3. **Crystal CDR & duplicate cooldown packet guard**:
   - Replaced `skillCooldown(a, ...)` with `self.SkillCooldown(a, baseCD, slot)` in `Cast`, and `self.SkillCooldown(a, 6000, -1)` for E charge regeneration.
   - Guarded `t.emitCD(a, self, slot, false, nowMS)` in `Cast` with `if a.ActiveCaster != self`.

## Tests added / run

- Added [ichigo_parity_test.go](file:///opt/project/BangBang_Offline/server-go/internal/domain/tanks/ichigo_parity_test.go) (`TestIchigoBehaviorCapabilitiesChargeRegenAndCrystalCDR`).
- Ran `gofmt -w internal/domain/tanks/hulu*.go internal/domain/tanks/ichigo*.go && go test -race -count=1 -run "Test.*Hulu|Test.*Ichigo|TestGoldenDiffAll81M6Tanks" ./internal/domain/tanks/...` -> PASS.
