# Parity Review: `tank_kirito` (TankID 10000096)

- **Python oracle**: [kirito_actions.py](file:///opt/project/BangBang_Offline/server/domain/actions/kirito_actions.py)
- **Go implementation**: [kirito.go](file:///opt/project/BangBang_Offline/server-go/internal/domain/tanks/kirito.go)
- **Parity tests**: [kirito_parity_test.go](file:///opt/project/BangBang_Offline/server-go/internal/domain/tanks/kirito_parity_test.go)

## Function map

| Python (`kirito_actions.py`) | Go (`kirito.go`) | Notes |
| --- | --- | --- |
| `on_spawn` / `_cooldown` | `OnSpawn` / `CooldownPacket` / `syncCooldownSlots` | Registers `passiveReadyAt`, buffs `371101`/`371102`, slot sync |
| `prevent_lethal_hit` / `_rescue` | `PreventLethalHit` / `rescue` | Lethal rescue & 30s passive CD |
| `_speed` / `blocked` / `interrupt` | `SpeedOverride` / `Blocked` / `Interrupt` / `IsReady` | Ready/vanish root & dash/vanish states |
| `_carry` / `kirito_wall` / `kirito_dash` | `carry` / `stepWall` / `stepDash` | Carried dash & wall-slam empower |
| `cast` | `HandlesSlot0Cast` / `Cast` | Slots `0`, `1`, `2` (15-cut burst), `10` (blink) + CDR |

## Cross-package callers/callees audit

- Checked `arena.Arena.AddActor` (`OnSpawn` vs dead `Init` for deadline registration).
- Checked `arena.TankActor.executeCast` (`HandlesSlot0Cast` & `ActiveCaster` guard).
- Checked `arena.TankActor.IsChannelingOrReady` (`IsReady() bool`).
- Checked `arena.Arena.CooldownPacket` (`CooldownPacket` + `Cooldowns.Get(slot)`).

## Findings

1. **Dead `Init` method**:
   - Moved `a.RegisterDeadline(&t.passiveReadyAt)` from unused `Init` into `OnSpawn`.
2. **Missing `HandlesSlot0Cast`, `IsReady`, `CooldownPacket`, and `Cooldowns` map sync**:
   - Added `HandlesSlot0Cast() bool`, `IsReady() bool`, `CooldownPacket`, and `syncCooldownSlots(self)` in `OnSpawn`.
3. **Crystal CDR & duplicate cooldown packet guard**:
   - Replaced `skillCooldown(a, baseCD)` with `self.SkillCooldown(a, baseCD, slot)` in `Cast`.
   - Guarded `t.emitCD(a, self, ..., false, nowMS)` in `Cast` with `if a.ActiveCaster != self`.

## Tests added / run

- Added [kirito_parity_test.go](file:///opt/project/BangBang_Offline/server-go/internal/domain/tanks/kirito_parity_test.go) (`TestKiritoBehaviorCapabilitiesAndCrystalCDR`).
- Ran `gofmt -w internal/domain/tanks/kirito*.go internal/domain/tanks/kurumi*.go && go test -race -count=1 -run "Test(Kirito|Kurumi|GoldenDiffAll81M6Tanks)" ./internal/domain/tanks/...` -> PASS.
