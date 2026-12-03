# Logic Parity Review: `zhuge` (`10000084`, `ZhugeActions`)

- **Python oracle**: `server/domain/actions/zhuge_actions.py`
- **Go implementation**: `server-go/internal/domain/tanks/zhuge.go`
- **Go parity tests**: `server-go/internal/domain/tanks/zhuge_parity_test.go`
- **XML references**: `TankBaseTemplate_table.xml` (`10000084`), `SkillTemplate_table.xml` (`358100`–`358931`), `BuffTemplate_table.xml` (`358101`–`358932`)

---

## Function Parity Table

| Python (`ZhugeActions`) | Go (`ZhugeBehavior`) | Status | Notes |
|---|---|---|---|
| `SLOTS` | `zhugeSlots` | `match` | All 3 weather kits (`0`: Wind, `1`: Thunder, `2`: Fog) match `358100..358901`. |
| `__init__` | `newZhugeBehavior` | `match` | Initializes `weather=0`, `assists`, `hitting`, `guardVersion=0`, `blockedAttacks`. |
| `_cooldown` | `emitCD`, `CooldownPacket` | `match` | Emits `1579` when `changed && id == 1`, else `1572` with `self.ID`. |
| `_resource` | `addMP` | `diff` | Go checked `self.InStasis(nowMS)` (which includes buff `357402`), whereas Python only checks `noel_box` (`self.AddMP` already checks `NoelBoxID != 0`). |
| `on_spawn` | `OnSpawn`, `queueEnergy` | `match` | Sets `MP=100`, `weather=0`, emits CDs for `{0,1,2,10}` (`changed=true`), applies `358911, 358912, 358931, 358932`, queues `zhuge_energy`. |
| `_deal` | `deal` | `diff` | Go checked `!target.IsNPC` instead of `!target.IsNPC && target.NPCTemplateID == 0` (`not target.info.get('npc_template')`). |
| `on_target_death` | `OnTargetDeath` | `diff` | Go checked `!victim.IsNPC` instead of `!victim.IsNPC && victim.NPCTemplateID == 0`. |
| `effect_blocked` | `EffectBlocked` | `diff` | Go ignored `a.CurrentFlight`, used `a.CurrentSlot == 0` (which is `0` by default outside `Update` in `arena.go`), and did not resolve `src`/`key` from `a.CurrentFlight`. |
| `_guard` | `tryGuard` | `diff` | In `zhuge_counter`, Go only checked XML `nEffectType == "54"` instead of `b.EffectType == 54` fallback; also `key == 0` during `CurrentFlight` failed to record/dedup `blockedAttacks`. |
| `reject_buff` | `RejectBuff` | `diff` | Go ignored `a.CurrentFlight` (both `Basic` and flight key `ID`) and relied on `a.CurrentSlot == 0` (`0` outside `Update`), causing queued skill buffs to be treated as basic attacks and bypass Fog E (`358921`). |
| `block_hit` | `BlockHit` | `diff` | `tryGuard` ignored `a.CurrentFlight.ID` when `a.DamageContextID == 0`. |
| `update` | `Update` | `match` | Prunes `assists` with `end <= now`. |
| `_bullet_hit` | `HandleFlight` (hit callback) | `diff` | Wind E (`358501`) in Go omitted `target.effect_blocked()` check after `applyBuffIDs(358501)`, still queuing `zhuge_landing` against stasis or Fog-E targets. |
| `_flight` | `HandleFlight` | `match` | Handles `358100` (pierce=false) and `358501` (pierce=true) with 36px contact radius. |
| `_area` | inline in `Cast` | `diff` | `358301` (Thunder Space) used `a.AddObject` instead of `a.AddFriendlyObjectWithType` (visible to allies only). |
| `_event` (`zhuge_energy`) | `queueEnergy` | `match` | Every 1000ms, alive + generation check, +5 MP. |
| `_event` (`zhuge_landing`) | `queueLanding` | `diff` | `endMS` was a raw `int64` closure value not shifted by `ShiftDeadlines`; `ShiftAll` would cause premature landing when `lifted == false`. |
| `_event` (`zhuge_counter`) | inline in `tryGuard` | `diff` | See `_guard` above (`nEffectType == 54` check). |
| `_event` (`zhuge_regen`) | `queueRegen` | `match` | Alive, generation, and `BuffVersion(358925)` checks; ticks at +1000/+2000 for 5% MaxHP heal + 5 MP. |
| `_event` (`zhuge_thunder_e`) | inline in `Cast` (`358201`) | `diff` | Pre-filtered `120`px in `areaEnemyTargets` before loop instead of per-target `Dist` check inside loop. |
| `_event` (`zhuge_wind_start`/`tick`) | inline in `Cast` (`358601`), `queueWind` | `diff` | `queueWind` emitted `MoveEvent` with `Direction: 0` instead of `8`, missed `InStasis` in `EffectBlocked` check on pull, and pre-filtered `196`px before loop. |
| `_event` (`zhuge_thunder_start`/`tick`) | inline in `Cast` (`358301`), `queueThunder` | `diff` | `358301` object not friendly-only; pre-filtered `96`px before loop. |
| `_event` (`zhuge_fog`) | inline in `Cast` (`358901`) | `match` | Spawns at `start`, removes at +1000, grants `358902` + `358903` to alive allies within `300`px. |
| `cast` | `Cast` | `diff` | Slot 10 interleaved `changed=true/false` CDs and emitted duplicate `1572` for slot 10 when called from `executeCast`; `cat == nil` fallback defaulted all skill CDs to `6000` instead of per-skill XML values. |
| *(Go interface)* | `HandlesSlot0Cast`, `ShiftDeadlines` | `extra-in-go` | Required Go `Behavior` hooks. |

---

## Go-vs-Python Findings (by Severity)

### High
1. **Slot 10 (R) duplicate S1572 & wrong packet order (`zhuge.go:384-388`)**:
   - Python returns `[1(true), 2(true), 10(true), 1(false), 2(false), 10(false)]`.
   - Go looped `for _, sl := range []int{1, 2, 10}` calling `emitCD(..., true)` then `emitCD(..., false)`, interleaving the packets AND emitting S1572 for slot 10 twice when invoked via `executeCast` (since `actor.go:3543` also emits `CooldownPacket` for `req.Slot`).
2. **Fog E (`358921`) `RejectBuff` / `EffectBlocked` / `BlockHit` broken for projectiles and queued casts (`zhuge.go:170, 226-262`)**:
   - Go computed `basic := a.CurrentSlot == 0` without checking `a.CurrentFlight` and without checking `a.ActiveCaster != nil` (in `arena.go`, `CurrentSlot` defaults to `0` during `pending` queued events). Consequently, every queued skill projectile / AoE was misclassified as `basic = true` and bypassed Fog E.
   - Go did not resolve `src` from `a.CurrentFlight.OwnerID` in `EffectBlocked`, nor fall back to `a.CurrentFlight.ID` when `a.DamageContextID == 0` during `FlightStep`.
3. **Wind E (`358501`) missing `target.effect_blocked()` check (`zhuge.go:291`)**:
   - Python calls `if target.effect_blocked(): return packets` after `_buff(358501)` so targets in stasis or protected by Fog E do not get `zhuge_landing` queued. Go always queued `zhuge_landing`.

### Medium
4. **Thunder Space (`358301`) visibility (`zhuge.go:435`)**:
   - Python wraps the initial `358301` object packet in `friendly(self, packet)` (visible only to caster's camp), while the `358305` warning object is broadcast to all. Go used `a.AddObject` (visible to all) instead of `a.AddFriendlyObjectWithType`.
5. **Wind Space (`358601`) pull `MoveEvent.Direction` (`zhuge.go:491`)**:
   - Python `move_event(pos, 0, 5, target.id)` packs `Direction = 8`. Go called `emitMoveScene` (`kit_helpers.go`), which leaves `Direction = 0`.
6. **`queueLanding` `endMS` unshifted on `ShiftAll` (`zhuge.go:293, 300-308`)**:
   - `endMS` was captured as a raw `int64` in the closure rather than an `arena.Deadline` shifted in `ShiftDeadlines`.

### Low
7. **`addMP` stasis check (`zhuge.go:77-82`)**:
   - Python `_resource` checks only `noel_box`, whereas Go checked `self.InStasis(nowMS)` (which also blocks under Strange R `357402`). `self.AddMP` already enforces `NoelBoxID != 0`.
8. **`NPCTemplateID` check in `deal` & `OnTargetDeath` (`zhuge.go:125, 137`)**:
   - Python checks `not target.info.get('npc_template')`; checking `!target.IsNPC && target.NPCTemplateID == 0` covers actors with `NPCTemplateID != 0` even if `IsNPC` is false.
9. **AoE distance re-entrancy (`zhuge.go:416, 444, 475, 508`)**:
   - Python checks `math.dist(...)` inside the loop after filtering `enemies(area=True)`. Passing `-1` to `areaEnemyTargets` and checking `geometry.Dist` inside the loop matches Python if an earlier hit moves a later target.
10. **Wind pull stasis check & Fog counter EffectType 54 check & `cat == nil` CD fallback (`zhuge.go:199, 355, 481-486`)**:
    - Check `tgt.InStasis(dueMS)` in `targetEffectBlocked`; check `b.EffectType == 54` before catalog lookup; use `a.Catalog` fallback and per-skill default cooldown map when `cat == nil`.

---

## Fixes Applied

1. **`server-go/internal/domain/tanks/zhuge.go`**:
   - Fixed Slot 10 (`R`) cooldown emission order to `[1(1579/1572), 2(1579/1572), 10(1579/1572), 1(1572), 2(1572), 10(1572)]`, suppressed duplicate S1572 for slot 10 when invoked via `executeCast`, and updated `Cooldowns` slot 10 skill ID to the new weather's R skill.
   - Fixed `EffectBlocked`, `RejectBuff`, and `tryGuard` to use `zhugeGuardKey` (`a.DamageContextID` falling back to `a.CurrentFlight.ID`), `zhugeIsBasic` (`a.CurrentFlight.Basic` when in flight, else `a.ActiveCaster != nil && a.CurrentSlot == 0`), and `a.CurrentFlight.OwnerID` as fallback `src` in `EffectBlocked`.
   - Added `targetEffectBlocked` check after `applyBuffIDs(358501)` in Wind E `HandleFlight` so targets in stasis or protected by Fog E do not get `zhuge_landing` queued.
   - Changed Thunder Space (`358301`) initial trap object to `a.AddFriendlyObjectWithType(arena.ObjectTypeMapObject, ...)` so only allies receive its S1556 spawn packet while `358305` warning stays global.
   - Emitted Wind Space (`358601`) pull `arena.MoveEvent` with `Direction: 8` directly, matching `combat_protocol.move_event`, and included `InStasis` in `targetEffectBlocked`.
   - Replaced raw `endMS int64` closure in `queueLanding` with tracked `*arena.Deadline` entries shifted by `ShiftDeadlines`.
   - Updated `addMP` to delegate directly to `self.AddMP(a, delta, false)` (`NoelBoxID != 0` only, matching Python `_resource`).
   - Updated `deal` and `OnTargetDeath` NPC check to `!IsNPC && NPCTemplateID == 0`.
   - Updated `zhuge_counter` EffectType 54 purge to check `b.EffectType == 54` before XML lookup.
   - Moved AoE radius checks inside loops (`358201`, `358301`, `queueWind`, `queueThunder`) and added per-skill fallback cooldowns (`zhugeDefaultSkillCD`) + `a.Catalog` fallback when `z.cat == nil`.
2. **`server-go/internal/domain/tanks/zhuge_parity_test.go`**:
   - Expanded `TestZhugeParityCapabilitiesAndCrystalCDR` (verifies R CD reset & exact 6-packet CD ordering without duplicate S1572).
   - Added `TestZhugeEnergyPassiveAndKillAssistMP`, `TestZhugeWindEBlocksLandingOnFogEAndShiftsCCImmuneLanding`, `TestZhugeWindSpacePullDirectionAndThunderSpaceFriendlyVisibility`, and `TestZhugeFogBasicVsSkillGuardAndDeathRespawn`.

---

## Shared-File Issues (Deferred to Phase 3)

1. **`server-go/internal/domain/arena/arena.go` (`Arena.CurrentSlot` & `Arena.Step` pending loop)**:
   - `Arena.CurrentSlot` is zero-initialized to `0` (and restored to `0` after `executeCast` and `Update`), so during queued `pending` events in `Step()` `a.CurrentSlot` is `0` instead of `-1`.
   - `Arena.Step()` does not populate `a.DamageContextID` (nor `a.ActiveCaster` for `FlightStep`) when executing queued `a.pending` events, unlike Python `battle_runtime.py:568-572` (`self.damage_context = flight.get('attack_key', (owner, order)) if flight else (owner, order)`). As a result, non-flight queued events (e.g. delayed AoE debuffs) still have `a.DamageContextID == 0` when calling `RejectBuff` / `EffectBlocked`.
2. **`server-go/internal/domain/tanks/kit_helpers.go` (`emitMoveScene`, lines 52-59)**:
   - `emitMoveScene` constructs `arena.MoveEvent` without setting `Direction: 8`, whereas Python `combat_protocol.move_event` always writes `direction = 8` (`<IhhhBB`).
3. **`server-go/internal/domain/tanks/factory.go` (`piercingStep`, lines 388-502)**:
   - Does not forward `proj.HPFraction`/`proj.Lifesteal`/`OnBulletHit` (matches Zhuge's Python `_bullet_hit`, noted for shared awareness).

---

## Known Python Bugs (ADR-0005)

1. **`zhuge_actions.py:37` (`_resource`)**: Checks only `getattr(self, 'noel_box', None)` instead of `self.in_stasis()`, so Strange's `357402` stasis does not suppress Zhuge's MP regen/kill MP. Ported faithfully via `self.AddMP` (`NoelBoxID != 0` only).
2. **`zhuge_actions.py:306, 337, 350` (`358601` & `358301`)**: Does not implement the 50% building damage reduction described in XML (`奇门八卦对建筑造成的伤害降低50%`). Ported faithfully without building reduction.

---

## Skill Description vs Python Discrepancies

1. **`358801` (卧龙神策·雾) MP cost**: `SkillTemplate_table.xml` `iMpCost` is `20` and `358501.szDesc` states `消耗20点能量`, while `358801.szDesc` states `消耗10点能量`. Python uses `cost = 20` (matching `iMpCost`).
2. **`358921` / `358923` (卧龙神策·雾 counter debuffs) duration**: `BuffTemplate_table.xml` `358921.szBuffDesc` says "沉默2秒" and `358923` has `iPersistTime=2000`, while `358501`/`358801` `szDesc` says "持续1秒" and `358922` has `iPersistTime=1000`. Python applies `358922` (1000ms) and explicitly overrides `358923` with `duration=1000`.
3. **`358601` / `358301` (奇门八卦) building damage**: `szDesc` says "奇门八卦对建筑造成的伤害降低50%", which is not implemented in `zhuge_actions.py`.
4. **`358901` (奇门八卦·雾)**: `SkillTemplate_table.xml` omits `iRange`/`iSelectRange`, and Python hardcodes spawning at caster `start` with radius `300`.
