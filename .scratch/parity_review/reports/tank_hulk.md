# Parity Review: `tank_hulk` (TankID 10000034)

- **Python oracle**: [hulk_actions.py](file:///opt/project/BangBang_Offline/server/domain/actions/hulk_actions.py)
- **Go implementation**: [hulk.go](file:///opt/project/BangBang_Offline/server-go/internal/domain/tanks/hulk.go)
- **Parity tests**: [hulk_parity_test.go](file:///opt/project/BangBang_Offline/server-go/internal/domain/tanks/hulk_parity_test.go)

## Function map

| Python (`hulk_actions.py`) | Go (`hulk.go`) | Notes |
| --- | --- | --- |
| `on_spawn` / `_cooldown` | `OnSpawn` / `CooldownPacket` / `syncCooldownSlots` | Buffs `308101`/`308102`, passive regen, slot sync |
| `attr_bonus` / `_speed` / `blocked` / `interrupt` | `AttrBonus` / `SpeedOverride` / `Blocked` / `Interrupt` / `IsReady` | Missing-HP armor & leap interrupt |
| `on_basic_damage` | `OnBasicDamage` | Rage heal + 10% CDR on slots `1`, `10` |
| `_event` (`hulk_land`) | `Cast` slot `1` landing closure | Live `ActorsInOrder()` `168px` AoE |
| `cast` | `HandlesSlot0Cast` / `Cast` | Slots `0`, `1`, `2`, `10` (`192px` live `ActorsInOrder()`) |

## Cross-package callers/callees audit

- Checked `arena.TankActor.executeCast` (`HandlesSlot0Cast` & `ActiveCaster` guard).
- Checked `arena.TankActor.IsChannelingOrReady` (`IsReady() bool`).
- Checked `arena.Arena.CooldownPacket` (`CooldownPacket` + `Cooldowns.Get(slot)`).
- Checked `arena.Arena.ActorsInOrder()` vs `areaEnemyTargets` for stealth AoE parity.

## Findings

1. **Stealth AoE target filtering**:
   - Python `hulk_land` (`hulk_actions.py:108`) and slot 10 (`hulk_actions.py:165`) iterate `actors.values()` without `IsAreaTargetable` filtering. Replaced `areaEnemyTargets` with live `ActorsInOrder()` loops.
2. **Missing `HandlesSlot0Cast`, `IsReady`, `CooldownPacket`, and `Cooldowns` map sync**:
   - Added `HandlesSlot0Cast() bool`, `IsReady() bool`, `CooldownPacket`, and `syncCooldownSlots(self)` in `OnSpawn`.
3. **Crystal CDR & duplicate cooldown packet guard**:
   - Replaced `skillCooldown(a, baseCD)` with `self.SkillCooldown(a, baseCD, slot)` in `Cast`.
   - Guarded `t.emitCD(a, self, ...)` in `Cast` with `if a.ActiveCaster != self`.

## Tests added / run

- Added [hulk_parity_test.go](file:///opt/project/BangBang_Offline/server-go/internal/domain/tanks/hulk_parity_test.go) (`TestHulkBehaviorCapabilitiesCrystalCDRAndStealthAoE`).
- Ran `gofmt -w internal/domain/tanks/hikari*.go internal/domain/tanks/hulk*.go && go test -race -count=1 -run "Test.*Hikari|Test.*Hulk|TestGoldenDiffAll81M6Tanks" ./internal/domain/tanks/...` -> PASS.
