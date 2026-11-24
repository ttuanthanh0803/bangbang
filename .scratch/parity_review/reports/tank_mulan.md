# Parity Review: `tank_mulan` (TankID 10000099)

- **Python oracle**: [mulan_actions.py](file:///opt/project/BangBang_Offline/server/domain/actions/mulan_actions.py)
- **Go implementation**: [mulan.go](file:///opt/project/BangBang_Offline/server-go/internal/domain/tanks/mulan.go)
- **Parity tests**: [mulan_parity_test.go](file:///opt/project/BangBang_Offline/server-go/internal/domain/tanks/mulan_parity_test.go)

## Function map

| Python (`mulan_actions.py`) | Go (`mulan.go`) | Notes |
| --- | --- | --- |
| `on_spawn` / `_cooldown` | `OnSpawn` / `CooldownPacket` / `syncCooldownSlots` | Registers `rWindow`, buffs `374101`/`374102`, slot sync |
| `_speed` / `blocked` / `cc_immune` / `interrupt` | `SpeedOverride` / `Blocked` / `CCImmune` / `Interrupt` / `IsReady` | Space charge root & death cleanup |
| `_mark` / `_swing` / `_release` | `mark` / `swing` / `release` | 4-mark proc, 3-hit E, charged Space strip |
| `mulan_sword_land` / `mulan_field` | `stepField` | Sword field & R2 window (`374411`) |
| `cast` | `HandlesSlot0Cast` / `Cast` | Slots `0`, `1`, `2`, `10` + CDR |

## Cross-package callers/callees audit

- Checked `arena.Arena.AddActor` (`OnSpawn` vs dead `Init` for deadline registration).
- Checked `arena.TankActor.executeCast` (`HandlesSlot0Cast` & `ActiveCaster` guard).
- Checked `arena.TankActor.IsChannelingOrReady` (`IsReady() bool`).
- Checked `arena.Arena.CooldownPacket` (`CooldownPacket` + `Cooldowns.Get(slot)`).

## Findings

1. **Dead `Init` method**:
   - Moved `a.RegisterDeadline(&t.rWindow)` from unused `Init` into `OnSpawn`.
2. **Missing `HandlesSlot0Cast`, `IsReady`, `CooldownPacket`, and `Cooldowns` map sync**:
   - Added `HandlesSlot0Cast() bool`, `IsReady() bool`, `CooldownPacket`, and `syncCooldownSlots(self)` in `OnSpawn`.
3. **Crystal CDR & duplicate cooldown packet guard**:
   - Replaced `skillCooldown(a, baseCD)` with `self.SkillCooldown(a, baseCD, slot)` in `Cast`.
   - Guarded slot `t.emitCD(..., false, nowMS)` calls in `Cast` with `if a.ActiveCaster != self`.

## Tests added / run

- Added [mulan_parity_test.go](file:///opt/project/BangBang_Offline/server-go/internal/domain/tanks/mulan_parity_test.go) (`TestMulanBehaviorCapabilitiesAndCrystalCDR`).
- Ran `gofmt -w internal/domain/tanks/minion*.go internal/domain/tanks/mulan*.go && go test -race -count=1 -run "Test(Minion|Mulan|GoldenDiffAll81M6Tanks)" ./internal/domain/tanks/...` -> PASS.
