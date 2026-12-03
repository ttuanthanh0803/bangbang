# Parity Review: `tank_kurumi` (TankID 10000095)

- **Python oracle**: [kurumi_actions.py](file:///opt/project/BangBang_Offline/server/domain/actions/kurumi_actions.py)
- **Go implementation**: [kurumi.go](file:///opt/project/BangBang_Offline/server-go/internal/domain/tanks/kurumi.go)
- **Parity tests**: [kurumi_parity_test.go](file:///opt/project/BangBang_Offline/server-go/internal/domain/tanks/kurumi_parity_test.go)

## Function map

| Python (`kurumi_actions.py`) | Go (`kurumi.go`) | Notes |
| --- | --- | --- |
| `on_spawn` / `_cooldown` | `OnSpawn` / `CooldownPacket` / `syncCooldownSlots` | Registers `comboUntil`, syncs slot 0/1/2/10 |
| `_speed` / `blocked` / `interrupt` | `SpeedOverride` / `Blocked` / `Interrupt` / `IsReady` | Windup root & control interrupt |
| `_beam` / `_refund` / `_flight` | `beam` / `refund` / `HandleFlight` / `stepField` | E-empowered beams, 500ms E refund, Space field |
| `cast` | `HandlesSlot0Cast` / `Cast` | Slots `0`, `1`, `2`, `10` (clone `370402`) + CDR |
| `KurumiClone` | `kurumiCloneBehavior` | Registers `passiveReadyAt` in `OnSpawn`, 2x dmg taken |

## Cross-package callers/callees audit

- Checked `arena.Arena.AddActor` (`OnSpawn` vs dead `Init` on both `KurumiBehavior` and `kurumiCloneBehavior`).
- Checked `arena.TankActor.executeCast` (`HandlesSlot0Cast` & `ActiveCaster` guard).
- Checked `arena.TankActor.IsChannelingOrReady` (`IsReady() bool`).
- Checked `arena.Arena.CooldownPacket` (`CooldownPacket` + `Cooldowns.Get(slot)`).

## Findings

1. **Dead `Init` methods**:
   - Moved `a.RegisterDeadline(&t.comboUntil)` (`KurumiBehavior`) and `a.RegisterDeadline(&c.passiveReadyAt)` (`kurumiCloneBehavior`) from unused `Init` into `OnSpawn`.
2. **Missing `HandlesSlot0Cast`, `IsReady`, `CooldownPacket`, and `Cooldowns` map sync**:
   - Added `HandlesSlot0Cast() bool`, `IsReady() bool`, `CooldownPacket`, and `syncCooldownSlots(self)` in `OnSpawn`.
3. **Crystal CDR & duplicate cooldown packet guard**:
   - Replaced `skillCooldown(a, baseCD)` with `self.SkillCooldown(a, baseCD, slot)` in `Cast`.
   - Guarded slot `t.emitCD(..., false, nowMS)` calls in `Cast` with `if a.ActiveCaster != self`.

## Tests added / run

- Added [kurumi_parity_test.go](file:///opt/project/BangBang_Offline/server-go/internal/domain/tanks/kurumi_parity_test.go) (`TestKurumiBehaviorCapabilitiesAndCrystalCDR`).
- Ran `gofmt -w internal/domain/tanks/kirito*.go internal/domain/tanks/kurumi*.go && go test -race -count=1 -run "Test(Kirito|Kurumi|GoldenDiffAll81M6Tanks)" ./internal/domain/tanks/...` -> PASS.
