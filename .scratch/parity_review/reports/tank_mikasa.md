# Parity Review: `tank_mikasa` (TankID 10000078)

- **Python oracle**: [mikasa_actions.py](file:///opt/project/BangBang_Offline/server/domain/actions/mikasa_actions.py)
- **Go implementation**: [mikasa.go](file:///opt/project/BangBang_Offline/server-go/internal/domain/tanks/mikasa.go)
- **Parity tests**: [mikasa_parity_test.go](file:///opt/project/BangBang_Offline/server-go/internal/domain/tanks/mikasa_parity_test.go)

## Function map

| Python (`mikasa_actions.py`) | Go (`mikasa.go`) | Notes |
| --- | --- | --- |
| `on_spawn` / `_cooldown` | `OnSpawn` / `CooldownPacket` / `syncCooldownSlots` | Registers `eNextCharge`/`spaceNextCharge`, syncs 3-charge slots |
| `update` / `_end_reload` / `interrupt` | `Update` / `endReload` / `Interrupt` / `IsReady` | Charge regen & R reload CDR |
| `_flight` / `mikasa_dash` | `HandleFlight` / `stepDash` | Wall/water-wall hook & dash |
| `cast` | `HandlesSlot0Cast` / `Cast` | Slots `0`, `1` (3-charge hook), `2` (3-charge), `10` (R) + CDR |

## Cross-package callers/callees audit

- Checked `arena.Arena.AddActor` (`OnSpawn` vs dead `Init` for deadline registration).
- Checked `arena.TankActor.executeCast` (`HandlesSlot0Cast` & `ActiveCaster` guard).
- Checked `arena.TankActor.IsChannelingOrReady` (`IsReady() bool`).
- Checked `arena.TankActor.SkillCooldown` (charge-skill slots `1`/`2` vs charge regen `slot=-1`).

## Findings

1. **Dead `Init` method**:
   - Moved `a.RegisterDeadline(&t.eNextCharge, &t.spaceNextCharge)` from unused `Init` into `OnSpawn`.
2. **Missing `HandlesSlot0Cast`, `IsReady`, `CooldownPacket`, and `Cooldowns` charge/slot sync**:
   - Added `HandlesSlot0Cast() bool`, `IsReady() bool`, `CooldownPacket`, `syncCooldownSlots`, and `syncChargeSlot` (`Maximum: 3`) on `OnSpawn`, `Update`, and `Cast`.
3. **Crystal CDR & duplicate cooldown packet guard**:
   - Replaced `skillCooldown(a, ...)` and raw `FireIntervalMS` with `self.SkillCooldown(a, baseCD, slot)` in `endReload` and `Cast`, and `self.SkillCooldown(a, 4000, -1)` for E/Space charge regeneration.
   - Guarded `t.emitCD(a, self, slot)` in `Cast` with `if a.ActiveCaster != self`.

## Tests added / run

- Added [mikasa_parity_test.go](file:///opt/project/BangBang_Offline/server-go/internal/domain/tanks/mikasa_parity_test.go) (`TestMikasaBehaviorCapabilitiesChargeRegenAndCrystalCDR`).
- Ran `gofmt -w internal/domain/tanks/mermaid*.go internal/domain/tanks/mikasa*.go && go test -race -count=1 -run "Test(Mermaid|Mikasa|GoldenDiffAll81M6Tanks)" ./internal/domain/tanks/...` -> PASS.
