# Night Wing (`10000114`) 3-Way Logic Parity Report

- **Tank Key**: `tank_nightwing`
- **Tank ID**: `10000114`
- **Python Oracle**: `server/domain/actions/nightwing_actions.py` (`NightWingActions`)
- **Go Implementation**: `server-go/internal/domain/tanks/nightwing.go` (`NightWingBehavior`)
- **Go Tests**: `server-go/internal/domain/tanks/nightwing_parity_test.go`
- **Shared Callers Checked**: `server/domain/battle/tank_actions.py`, `server/domain/battle/melee_common.py`, `server/domain/battle/borrowed_e.py`, `server/domain/battle/borrowed_e_rules.py`, `server/domain/battle/kakashi_borrowing.py`, `server/domain/bots/bot_ai09.py`, `server-go/internal/domain/arena/actor.go`, `server-go/internal/domain/arena/arena.go`, `server-go/internal/domain/tanks/factory.go`, `server-go/internal/domain/tanks/kakashi.go`, `server-go/internal/domain/tanks/borrowed_e_rules.go`, `server-go/internal/domain/bots/profiles_ai01_20.go`.

---

## Function Parity Table

| Python (`NightWingActions`) | Go (`NightWingBehavior`) | Status | Notes |
|---|---|---|---|
| `SLOTS` | `nightWingSlots` | `match` | `{0: 390100, 1: 390201, 2: 390301, 10: 390401}` |
| `__init__` | `NewNightWingBehavior` / `Init` | `diff` | Missing `dodge_rolls` cache (`OrderedMap`, max 256) and `borrowed` flag. |
| `_cooldown` | `CooldownPacket` / `emitCD` | `diff` | `emitCD` returned early whenever `a.ActiveCaster == self`, dropping slot 0 `S1579`/`S1572` on `Cast(slot=1)` and on `RemoveBuff(390204)` during `Cast(slot=0)`. |
| `_resource` | `resource` | `diff` | Go checked `self.InStasis(nowMS)` instead of `self.NoelBoxID != 0` (Python only suppresses for `noel_box`). |
| `on_spawn` | `OnSpawn` | `diff` | Go iterated `nightWingSlots` map in non-deterministic order; did not reset `dodgeRolls`. |
| `blocked` | `Blocked` | `match` | `t.ready != nil || t.BaseBehavior.Blocked(...)` |
| `_speed` | `SpeedOverride` | `match` | Returns `(0, true)` when `t.ready != nil`. |
| `is_untargetable` | `IsUntargetable` | `match` | `(HasBuff(390201) || HasBuff(390304)) && !hasType32`. |
| `remove_buff` | `RemoveBuff` | `diff` | `RemoveBuff(390204)` called `emitCD` which was blocked when `ActiveCaster == self`. |
| `_break_stealth` | `breakStealth` | `diff` | Go called `removeBuffIDs` unconditionally without `HasBuff` check, bumping `BuffVersions` and calling `SyncSpeed` on no-op. |
| `on_damage` | `OnDamage` | `match` | Calls `breakStealth` when `HPLoss > 0`. |
| `block_hit` | `BlockHit` | `diff` | Missing `dodge_rolls` per-`damage_context` key cache (256-entry FIFO) so multi-component hits inside one cast rolled RNG independently and failed 500ms ICD. |
| `update` | `Update` | `diff` | Go emitted `S1572` once after the loop instead of per charge, and loop condition skipped clearing `rNextCharge` if `rCount == 2`. |
| `interrupt` | `Interrupt` | `match` | Emits `S1583` and clears `ready`; clears `channel` only if `!Alive`; calls `SyncSpeed`. |
| `on_control` | `OnControl` | `match` | Calls `Interrupt` for `nEffectType` in `{30, 35, 66}`. |
| `_mark` | `mark` | `match` | 1..4 stack replacement (`390111..390114`), 5th stack triggers `390115` + `390117` (3000ms) and creates/refreshes `nwWound`. |
| `_hit` | `hit` | `diff` | Missing `borrowed` mode (`night_hit` in `borrowed_e_rules.py` for Kakashi borrowing E: skips distance factor, `mark`, and +5 MP; +25 MP goes to host without 100 cap). |
| `_flight` | `HandleFlight` | `diff` | `CheckAbsorbed` was inside the `contacts` loop instead of before contact detection; `total` in linear interpolation lacked `max64(1, ...)`. |
| `_event('night_energy')` | `stepEnergy` | `match` | 3000ms periodic `+10` MP gated by `Alive && Generation == gen`. |
| `_event('night_wound')` | `stepWound` | `match` | 20ms movement integration (`w.distance / 100` -> true periodic damage `0.5*power`), 1000ms physical periodic damage `0.5*power`, `buff_versions` check, 3000ms end. |
| `_event('night_trace')` / `_event('night_trace_show')` | `stepTrace` | `match` | 500ms initial delay, 750ms cadence, spawns `390211` -> swaps at +500ms to `390212` -> expires at +750ms. |
| `_event('night_cast')` / `_event('night_ghost')` | `Cast` inline closures | `match` | 100ms windup (`ready`), R shoots 3x `390401` (`0, -30, +30` deg, `0.15*power`, `through_walls=true`), Space applies `390305` and spawns 12x `390311` every 250ms (`0.5*power`, `through_walls=true`). |
| `cast` | `Cast` | `diff` | Missing `borrowed` MP/emitCD isolation when piloted by Kakashi E. |
| — | `HandlesSlot0Cast`, `IsReady` | `extra-in-go` | Required Go `arena` interface hooks (`executeCast` slot 0 override and `IsChannelingOrReady`). |
| — | `SetBorrowedMode` | `missing-in-go` | Needed for `arena.BorrowableBehavior` isolation (`borrowed_e_rules.py` `night_hit`). |

---

## Go-vs-Python Findings

### High
1. **`emitCD` suppresses slot 0 updates when `ActiveCaster == self` (`nightwing.go:121-124`)**:
   - Casting E (`slot=1`) sets `390204` and must emit `S1579` (for `ID==1`) / `S1572` (for others) on slot 0 with skill `390221`. Because `a.ActiveCaster == self` inside `executeCast`, `emitCD` returned early and dropped the packet.
   - Casting an enhanced basic attack (`slot=0` with `390204`) removes `390204`, whose `RemoveBuff` hook calls `t.emitCD(a, self, 0, true, nowMS)` to revert slot 0 back to `390100`; this was likewise dropped.
2. **Missing `dodge_rolls` per-`damage_context` cache in `BlockHit` (`nightwing.go:226-236`)**:
   - Python caches dodge rolls per `damage_context` key (bounded to 256 FIFO entries, cleared on `on_spawn`) so multi-hit/multi-component damage in one cast shares the same dodge outcome without burning extra RNG rolls, hitting the 500ms ICD, or re-applying `390131`.
3. **Missing `SetBorrowedMode` (`BorrowableBehavior`) for Kakashi borrowed E (`nightwing.go`)**:
   - Python `borrowed_e_rules.py` overrides `_hit` to `night_hit` for tank `10000114` when borrowed by Kakashi (`10000055`): no distance damage bonus, no `390111..390115` marks/wounds, no +5 hit energy, and +25 energy goes to host MP without clamping to 100.

### Medium
4. **`resource` checks `self.InStasis(nowMS)` instead of `self.NoelBoxID != 0` (`nightwing.go:139`)**:
   - Python `_resource` only suppresses for `noel_box`, not `dora_travel` or TimeHunter's `357402`.
5. **`breakStealth` unconditionally calls `RemoveBuffByTemplate` (`nightwing.go:216-218`)**:
   - Python `_break_stealth` checks `self.has_buff(t, now)` before removing `390201` and `390304`. Calling `RemoveBuffByTemplate` when absent bumps `BuffVersions` and triggers `SyncSpeed` unnecessarily.
6. **`HandleFlight` checks `CheckAbsorbed` inside the `contacts` loop (`nightwing.go:492`)**:
   - Moving `a.CheckAbsorbed` before the `contacts` loop ensures projectile-absorbing shields (e.g. Aquaman dash shield) intercept `390401`/`390411`/`390311` even when the shield owner's 36px body is not in `contacts`.

### Low
7. **`Update` loop emits `S1572` once after the loop (`nightwing.go:238-251`)**:
   - Python appends `self._cooldown(10)` on each charge gain iteration and loops `while self.r_next_charge and now >= self.r_next_charge`.
8. **Non-deterministic `range nightWingSlots` in `OnSpawn` (`nightwing.go:161`)**:
   - Replaced with ordered slice `[]int{0, 1, 2, 10}`.
9. **`HandleFlight` denominator safety (`nightwing.go:465`)**:
   - Guard `Finish - Begin` with `max64(1, ...)`.

---

## Fixes Applied

1. Added `borrowed bool`, `SetBorrowedMode(bool)`, `AddResource(...)` (`arena.ResourceProvider`), and `dodgeRolls *pycompat.OrderedMap[nwDodgeKey, bool]` (capped at 256 FIFO entries, reset in `OnSpawn`) to `NightWingBehavior`.
2. Updated `emitCD` to `if t.borrowed { return }` and `if a.ActiveCaster == self && !changed && a.CurrentSlot == slot { return }` so `changed=true` slot 0 updates emit during `Cast`.
3. Updated `resource` to check `if self.NoelBoxID != 0 { return }` instead of `self.InStasis(nowMS)`, and updated `OnSpawn` to set `self.MaxMP = 100` (when `!t.borrowed`) so `ResourceProvider` and `MaxMP` match other energy tanks.
4. Updated `OnSpawn` to iterate `[]int{0, 1, 2, 10}` deterministically and clear `t.dodgeRolls`.
5. Updated `breakStealth` to check `self.HasBuff(tmpl, nowMS)` before `RemoveBuffByTemplate`.
6. Updated `BlockHit` to cache dodge decisions per shared `DamageContextID` (`a.DamageContextID != 0 && !opts.Reflected && source != nil && a.ActiveCaster == source`) with FIFO 256 eviction, and check `!t.passiveReadyAt.Active || nowMS >= t.passiveReadyAt.AtMS`.
7. Updated `Update` to loop `for t.rNextCharge.Active && nowMS >= t.rNextCharge.AtMS` with `min(2, t.rCount+1)` and emit `S1572` per charge gained.
8. Updated `hit` and `Cast` to respect `t.borrowed` (`night_hit` rules and `self.AddMP` when borrowed).
9. Updated `HandleFlight` to run `a.CheckAbsorbed` before `contacts` and guard `max64(1, proj.Finish.AtMS-proj.Begin.AtMS)`.

---

## Shared-File Issues (Deferred to Phase 3)

- `server-go/internal/domain/tanks/factory.go:411-432` (`piercingStep`): checks water walls (`a.WaterWallRects(nowMS)`) in addition to static `WallContact`, whereas Python `melee_common.py:120` (`piercing_step`) only checks static `wall_contact`.
- `server-go/internal/domain/arena/actor.go:3036-3056` (`launchMapAmmoExtra`): does not copy `Context: base.Context` onto map-ammo extra shots (unlike Python `map_objects.py:615`).
- `server-go/internal/domain/bots/profiles_ai01_20.go:1526-1530`: Go AI09 support check does not include the `actor.channel && actor.channel['end'] > now` guard from `server/domain/bots/bot_ai09.py:67`.

---

## Known Python Bugs (ADR-0005)

- None identified in `nightwing_actions.py` that require special divergence; all Python behaviors (such as `self.channel` not clearing early when target cleanses `390305` and `w.next_tick_at` not resetting on wound refresh) are preserved faithfully in Go.

---

## Skill Description vs Python Discrepancies

1. **Basic Attack (`390100`) & Enhanced Basic (`390221`) `iWidth` & Effect `fAddVal`**:
   - XML `SkillTemplate_table.xml` specifies `iWidth=48` for `390100`, `390221`, `390401`, `390411`, whereas Python `piercing_step` and `actor_contact` use the default `36`px contact radius.
   - XML `EffectTemplate_table.xml` lists `390100` `fAddVal=1.5` / `fEffectUpperRate=0.75` and `390221` `fAddVal=2.25` / `fEffectUpperRate=1.125`, whereas Python uses `0.5 * [1..2]` (`[0.5, 1.0]`) and `0.75 * [1..2]` (`[0.75, 1.50]`) matching the skill description (`普攻减少50%`, `下一次普攻伤害提高50%`, `距离越近最多提高100%`).
2. **E Buff `390202` `szBuffDesc`**:
   - XML `BuffTemplate_table.xml` `390202` has `szBuffDesc="移动速度提高100%"` while `fEffectValA="0.5"` (+50%) and Skill `390201` `szDesc` states `移动速度提高50%`. Python uses `fEffectValA=0.5` (+50%).
3. **R Returning Dart (`390411`) E Cooldown Reduction**:
   - XML `EffectTemplate_table.xml` `390413` (linked to `390411`) has `nEffectValB=5` (5% E CD reduction), whereas `390403` (linked to `390401`) has `nEffectValB=10` (10%). XML `390401` `szDesc` says `每次造成伤害都将降低【E技能-暗影突袭】10%的冷却`, and Python applies 10% (`D('.9')`) for both `390401` and `390411`.
4. **Dodge (`390103`/`390131`) 500ms ICD**:
   - XML `390401` `szDesc` mentions `25%几率闪避敌方的直接伤害` without mentioning an internal cooldown; Python implements a 500ms ICD (`self.passive_ready_at = now + 500`) matching `BuffTemplate_table.xml` `390103` `iCoolTime=500`.
5. **Wound Buff `390117` Duration & `390115` `fFixParam`**:
   - XML `BuffTemplate_table.xml` `390117` has `iPersistTime=3100`, while Python explicitly applies `duration=3000`. XML `390115` has `fFixParam=0.005`, while `390117` has `fFixParam=0.5` and Python deals `0.5 * power` for both physical DoT and true movement-tear damage.
