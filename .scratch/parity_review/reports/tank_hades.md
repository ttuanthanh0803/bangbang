# Parity Review: `tank_hades` (TankID 10000092)

- **Python oracle**: [hades_actions.py](file:///opt/project/BangBang_Offline/server/domain/actions/hades_actions.py)
- **Go implementation**: [hades.go](file:///opt/project/BangBang_Offline/server-go/internal/domain/tanks/hades.go)
- **Parity tests**: [hades_parity_test.go](file:///opt/project/BangBang_Offline/server-go/internal/domain/tanks/hades_parity_test.go)

## Function map

| Python (`hades_actions.py`) | Go (`hades.go`) | Notes |
| --- | --- | --- |
| `on_spawn` / `_cooldown` | `OnSpawn` / `CooldownPacket` / `syncCooldownSlots` | Syncs all 4 slots & ranged E bank |
| `attr_bonus` / `blocked` / `cc_immune` / `reject_buff` / `_speed` | `AttrBonus` / `Blocked` / `CCImmune` / `IsUntargetable` / `DamageImmune` / `RejectBuff` / `SpeedOverride` / `IsReady` | Vanish & melee/ranged form |
| `_switch` / `remove_buff` | `switchForm` / `RemoveBuff` | Independent `eBanks` & melee buffs |
| `on_bullet_hit` / `interrupt` / `_domain` | `OnBulletHit` / `Interrupt` / `stepDomain` | Ranged R CDR & fear domain |
| `cast` | `HandlesSlot0Cast` / `Cast` | Slots `0`, `1`, `2`, `10` + CDR |

## Cross-package callers/callees audit

- Checked `arena.TankActor.executeCast` (`HandlesSlot0Cast` & `ActiveCaster` guard).
- Checked `arena.TankActor.IsChannelingOrReady` (`IsReady() bool`).
- Checked `arena.Arena.CooldownPacket` (`CooldownPacket` + `Cooldowns.Get(slot)`).
- Checked `arena.TankActor.SkillCooldown(a, baseCD, slot)`.

## Findings

1. **Missing `HandlesSlot0Cast`, `IsReady`, `CooldownPacket`, and `Cooldowns` map sync**:
   - Added `HandlesSlot0Cast() bool`, `IsReady() bool`, `CooldownPacket`, and `syncCooldownSlots(self)` in `OnSpawn`.
2. **Crystal CDR & duplicate cooldown packet guard**:
   - Replaced `skillCooldown(a, baseCD)` with `self.SkillCooldown(a, baseCD, slot)` in `Cast`.
   - Guarded slot `emitCD(..., false, nowMS)` calls in `Cast` with `if a.ActiveCaster != self` (preserving `changed=true` skill-icon switch packets).

## Tests added / run

- Added [hades_parity_test.go](file:///opt/project/BangBang_Offline/server-go/internal/domain/tanks/hades_parity_test.go) (`TestHadesBehaviorCapabilitiesAndCrystalCDR`).
- Ran `gofmt -w internal/domain/tanks/gundam*.go internal/domain/tanks/hades*.go && go test -race -count=1 -run "Test.*Gundam|Test.*Hades|TestGoldenDiffAll81M6Tanks" ./internal/domain/tanks/...` -> PASS.
