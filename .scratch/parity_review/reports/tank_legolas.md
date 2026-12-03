# Parity Review: `tank_legolas` (TankID 10000041)

- **Python oracle**: [legolas_actions.py](file:///opt/project/BangBang_Offline/server/domain/actions/legolas_actions.py)
- **Go implementation**: [legolas.go](file:///opt/project/BangBang_Offline/server-go/internal/domain/tanks/legolas.go)
- **Parity tests**: [legolas_parity_test.go](file:///opt/project/BangBang_Offline/server-go/internal/domain/tanks/legolas_parity_test.go)

## Function map

| Python (`legolas_actions.py`) | Go (`legolas.go`) | Notes |
| --- | --- | --- |
| `__init__` / `_cooldown` | `OnSpawn` / `CooldownPacket` / `syncCooldownSlots` | Registers `eNextCharge`, syncs E charges (`Maximum: 3`) |
| `update` / `blocked` / `interrupt` | `Update` / `Blocked` / `Interrupt` / `IsReady` | Charge regen & rain windup interrupt |
| `_detonate` / `_push` / `_flight` | `detonate` / `pushTarget` / `HandleFlight` / `stepField` | 3-stage marks, push & arrow rain fields |
| `cast` | `HandlesSlot0Cast` / `Cast` | Slots `0`, `1` (3-charge), `2`, `10` (rain) + CDR |

## Cross-package callers/callees audit

- Checked `arena.Arena.AddActor` (`OnSpawn` vs dead `Init` for deadline registration).
- Checked `arena.TankActor.executeCast` (`HandlesSlot0Cast` & `ActiveCaster` guard).
- Checked `arena.TankActor.IsChannelingOrReady` (`IsReady() bool`).
- Checked `arena.TankActor.SkillCooldown` (charge-skill slot `1` vs charge regen `slot=-1`).

## Findings

1. **Dead `Init` method**:
   - Moved `a.RegisterDeadline(&t.eNextCharge)` from unused `Init` into `OnSpawn`.
2. **Missing `HandlesSlot0Cast`, `IsReady`, and `Cooldowns` charge/slot sync**:
   - Added `HandlesSlot0Cast() bool`, `IsReady() bool`, `syncCooldownSlots`, and `syncECharge` (`Maximum: 3`) on `OnSpawn`, `Update`, and `Cast`.
3. **Crystal CDR & duplicate cooldown packet guard**:
   - Replaced `skillCooldown(a, ...)` with `self.SkillCooldown(a, baseCD, slot)` in `Cast`, and `self.SkillCooldown(a, 6000, -1)` for E charge regeneration.
   - Guarded `t.emitCD(a, self, slot)` in `Cast` with `if a.ActiveCaster != self`.

## Tests added / run

- Added [legolas_parity_test.go](file:///opt/project/BangBang_Offline/server-go/internal/domain/tanks/legolas_parity_test.go) (`TestLegolasBehaviorCapabilitiesChargeRegenAndCrystalCDR`).
- Ran `gofmt -w internal/domain/tanks/laclongquan*.go internal/domain/tanks/legolas*.go && go test -race -count=1 -run "Test(LacLongQuan|Legolas|GoldenDiffAll81M6Tanks)" ./internal/domain/tanks/...` -> PASS.
