# Parity Review: `tank_joker` (TankID 10000071)

- **Python oracle**: [joker_actions.py](file:///opt/project/BangBang_Offline/server/domain/actions/joker_actions.py)
- **Go implementation**: [joker.go](file:///opt/project/BangBang_Offline/server-go/internal/domain/tanks/joker.go)
- **Parity tests**: [joker_parity_test.go](file:///opt/project/BangBang_Offline/server-go/internal/domain/tanks/joker_parity_test.go)

## Function map

| Python (`joker_actions.py`) | Go (`joker.go`) | Notes |
| --- | --- | --- |
| `on_spawn` / `_cooldown` | `OnSpawn` / `CooldownPacket` / `syncCooldownSlots` | Registers deadlines, syncs E charges (`Maximum: 3`) |
| `update` / `_proc` / `_visibility` | `Update` / `proc` / `IsUntargetable` | Charge regen, 8% heal/CDR proc, stealth untargetability |
| `on_bullet_hit` / `joker_tear` | `OnBulletHit` / `tearStart` / `tearTick` | Distance-based soul tear (`24px`) |
| `cast` | `HandlesSlot0Cast` / `Cast` | Slots `0`, `1` (3-charge box), `2`, `10` (clone `451401`) |
| `JokerClone` | `jokerCloneBehavior` | 2000ms clone & `2.7x` death explosion |

## Cross-package callers/callees audit

- Checked `arena.TankActor.executeCast` (`HandlesSlot0Cast` & `ActiveCaster` guard).
- Checked `arena.Arena.CooldownPacket` (`CooldownPacket` + `Cooldowns.Get(slot)` charges).
- Checked `arena.TankActor.SkillCooldown` (charge-skill slot `1` vs charge regen `slot=-1`).

## Findings

1. **Missing `HandlesSlot0Cast` and `Cooldowns` charge/slot sync**:
   - Added `HandlesSlot0Cast() bool`, `syncCooldownSlots`, and `syncECharge` (`Maximum: 3`) on `OnSpawn`, `Update`, `proc`, and `Cast`.
2. **Crystal CDR & duplicate cooldown packet guard**:
   - Replaced `skillCooldown(a, ...)` with `self.SkillCooldown(a, baseCD, slot)` in `Cast`, and `self.SkillCooldown(a, 8000, -1)` for E charge regeneration.
   - Guarded `j.emitCD(a, self, slot)` in `Cast` with `if a.ActiveCaster != self`.

## Tests added / run

- Added [joker_parity_test.go](file:///opt/project/BangBang_Offline/server-go/internal/domain/tanks/joker_parity_test.go) (`TestJokerBehaviorCapabilitiesChargeRegenAndCrystalCDR`).
- Ran `gofmt -w internal/domain/tanks/ironman*.go internal/domain/tanks/joker*.go && go test -race -count=1 -run "Test.*IronMan|Test.*Joker|TestGoldenDiffAll81M6Tanks" ./internal/domain/tanks/...` -> PASS.
