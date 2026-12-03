# Parity Review: `laclongquan` (`10000094`)

- **Python oracle**: [`server/domain/actions/laclongquan_actions.py`](file:///opt/project/BangBang_Offline/server/domain/actions/laclongquan_actions.py) (`LacLongQuanActions`)
- **Go implementation**: [`server-go/internal/domain/tanks/laclongquan.go`](file:///opt/project/BangBang_Offline/server-go/internal/domain/tanks/laclongquan.go) (`LacLongQuanBehavior`)
- **Go tests**: [`server-go/internal/domain/tanks/laclongquan_parity_test.go`](file:///opt/project/BangBang_Offline/server-go/internal/domain/tanks/laclongquan_parity_test.go)

---

## Function Parity Table

| Python (`LacLongQuanActions`) | Go (`LacLongQuanBehavior`) | Pre-Fix Status | Notes |
|---|---|---|---|
| `__init__` | `NewLacLongQuanBehavior`, `HandlesSlot0Cast`, `syncCooldownSlots` | `diff` | `syncCooldownSlots` iterated Go map `lacSlots` in random order |
| `_cooldown` | `CooldownPacket`, `emitCD` | `diff` | Uses `Buffs.Values()` scan instead of `BuffByTemplate(387313, nowMS)` |
| `on_spawn` | `OnSpawn` | `match` | Registers deadlines, resets state, adds `387101` shield (15% MaxHP), emits CD for slots 0, 1, 2 |
| `attr_bonus` | `AttrBonus` | `diff` | Uses `Buffs.Values()` scan instead of `BuffByTemplate(387313, nowMS)` |
| `blocked` | `Blocked` | `match` | Returns `t.dash != nil || t.BaseBehavior.Blocked(...)` |
| `interrupt` | `Interrupt` | `diff` | Emitted `MoveEvent{Direction: 0, Kind: 5}` instead of `EncodeStopMove` (`S1554`); `ForcedUntil.Clear()` vs `Set(nowMS)` |
| `remove_buff` | `RemoveBuff` | `diff` | Unconditionally removed `387351..387354` instead of checking `HasBuff` first |
| `on_shield_break` | `OnShieldBreak` | `match` | 15s respawn timer (`lac_shield`), `387102`/`387104` buffs, `2.31 * iAttack` physical AoE (192px) + `387105` slow |
| `_targets` | `targets` | `match` | Filters `areaEnemyTargets` and excludes targets blocked by `WaterWallRects` |
| `_flight` | `HandleFlight` | `match` | Delegates `387311` to `piercingStep(..., pierce=false, contactRadius=48)` |
| `_water_hit` | `HandleFlight` callback | `diff` | Half-damage checked `en.IsNPC` instead of `map_turret`/`base`; missing-HP heal lacked `max(0, ...)` clamp; scanned `Buffs.Values()` |
| `_push` | `stepDash` push block | `diff` | Emitted `MoveEvent` via `emitMoveScene` (`Direction: 0`) instead of `Direction: 8` |
| `_event('lac_visual_remove')` | inline `a.Queue` callbacks | `match` | Calls `ar.RemoveObject(id, true)` |
| `_event('lac_shield')` | inline `a.Queue` in `OnShieldBreak` | `match` | Re-adds `387101` 15% MaxHP shield if `Alive && Generation == gen` |
| `_event('lac_dash')` | `stepDash` | `diff` | Missing `accept_water_reclip` (blocked by shared `arena.TankActor`/`thuytinh.go`); dash end emitted `emitMoveScene(..., 0, 5)` instead of `EncodeStopMove` (`S1554`); half-damage checked `tgt.IsNPC` instead of `map_turret`/`base` |
| `_event('lac_form_end')` | inline `a.Queue` in `Cast` slot 2 | `match` | Resets `t.form`, sets slot 2 CD `dueMS + SkillCooldown(30000, 2)`, removes `387301..387304, 387318`, emits slot 0 & 2 CD, calls `SyncSpeed` |
| `_event('lac_wave')` | `fireWave` in `Cast` slot 2 | `diff` | Missing `if ar.Finished() { return }` guard at start of `fireWave` |
| `cast` | `Cast` | `diff` | Slot 0 used `SkillCooldown(..., 0)` instead of `FireIntervalMS` directly; Slot 1 start emitted `Direction: 0` instead of `8`; Slot 10 priority checked `cand.IsNPC` instead of `NPCTemplateID != 0 \|\| IsNPC \|\| IsMapObject \|\| IsSummon` and half-damage checked `en.IsNPC` instead of `map_turret`/`base`; end of `Cast` emitted duplicate `S1572` for `ID != 1` when `ActiveCaster == self` |

---

## Go-vs-Python Findings

### High Severity
1. **Structure half-damage checked `IsNPC` instead of `map_turret` / `base` (`HandleFlight`, `stepDash`, `Cast` slot 10)**
   - Python (`laclongquan_actions.py:123, 201, 370`) halves damage only when `enemy.info.get('map_turret') or enemy.info.get('base')`.
   - Go (`laclongquan.go:224, 323, 560`) checked `IsNPC`, which erroneously halved damage against PvE monsters, jungle creeps, world bosses, robos, and summons, and failed to halve damage if a turret/base lacked `IsNPC`.
   - Fix: introduce `isLacStructure(target)` checking `target.IsMapTurret || target.IsBase || target.Name == "map_turret" || target.Name == "base" || target.Stats["map_turret"] == "1" || target.Stats["base"] == "1"`.

2. **Dash stop packets emitted `MoveEvent{Direction: 0, Kind: 5}` in `S1564` instead of `EncodeStopMove` (`S1554`) (`Interrupt`, `stepDash`)**
   - Python (`laclongquan_actions.py:70, 197`) emits `stop_move(self.scene_id, self.id, pos)` (`S1554`).
   - Go (`laclongquan.go:160, 313`) called `emitMoveScene(..., 0, 5)`, which populates `Direction: 0` in `S1564` so `ImmediatePositions` (`packets.go:1131`, requiring `kind == 5 && direction == 8 && speed == 0`) does not even convert it to `S1554`.
   - Fix: emit `arena.EncodeStopMove(a.SceneID, uint32(self.ID), int16(pos.X), int16(pos.Y))` directly.

### Medium Severity
3. **Dash / push `MoveEvent` emitted `Direction: 0` instead of `Direction: 8` (`stepDash`, `Cast` slot 1)**
   - Python `move_event(..., speed, 1)` (`combat_protocol.py:33`) sets `direction=8`.
   - Go (`laclongquan.go:295, 474`) called `emitMoveScene`, which hardcodes `Direction: 0`.
   - Fix: append `arena.MoveEvent` with `Direction: 8` directly via `emitLacMoveScene`.

4. **Slot 10 (R) target priority checked `cand.IsNPC` instead of `npc_template` semantics (`Cast` slot 10)**
   - Python (`laclongquan_actions.py:273`) uses `bool(a.info.get('npc_template'))` so tanks take priority over all NPCs/turrets/bases/summons/map objects.
   - Go (`laclongquan.go:383`) checked `cand.IsNPC` only.
   - Fix: use `isNonTank := cand.NPCTemplateID != 0 || cand.IsNPC || cand.IsMapObject || cand.IsSummon`.

5. **Duplicate `S1572` cooldown emission for non-ID-1 actors (`Cast` slots 1, 2, 10)**
   - `actor.go:3543` (`executeCast`) always emits `CooldownPacket` (`S1572`) after `Behavior.Cast` returns `true` and emitted scene/packets.
   - `laclongquan.go:571` unconditionally called `t.emitCD(a, self, slot, true, nowMS)`, emitting a duplicate `S1572` when `self.ID != 1` (while when `self.ID == 1`, `emitCD(..., true)` emits `S1579`).
   - Fix: guard `if a.ActiveCaster != self || self.ID == 1 { t.emitCD(a, self, slot, true, nowMS) }`.

6. **`_water_hit` missing-HP heal clamp (`HandleFlight`)**
   - Python (`laclongquan_actions.py:132`) clamps `max(D(0), self.max_hp - self.hp) * D('.05')`.
   - Go (`laclongquan.go:240`) did `decSub(a.DecCtx, self.MaxHP, self.HP)` without clamping negative values.
   - Fix: clamp `missing` to zero if `missing.Sign() < 0`.

7. **`RemoveBuff` removed `387351..387354` unconditionally (`RemoveBuff`)**
   - Python (`laclongquan_actions.py:81-83`) checks `if self.has_buff(visual, now):` before `remove_buff(visual, now)` so absent visuals do not increment `BuffVersions` or trigger `SyncSpeed`.
   - Fix: guard each visual with `if self.HasBuff(vis, nowMS)`.

### Low Severity
8. **Deterministic slot initialization & `BuffByTemplate` lookup**
   - `syncCooldownSlots` iterated `lacSlots` Go map in random order when populating `OrderedMap`; changed to `[]int{0, 1, 2, 10}`.
   - `CooldownPacket`, `emitCD`, `AttrBonus`, `HandleFlight`, and `Cast` scanned `self.Buffs.Values()` for `387313`; switched to `self.BuffByTemplate(387313, nowMS)`.
   - `Interrupt` called `self.ForcedUntil.Clear()` / `stepDash` called `cur.ForcedUntil.Clear()` instead of `Set(nowMS)` / `Set(dueMS)`.
   - `Cast` slot 0 called `self.SkillCooldown(a, self.FireIntervalMS(a, nowMS), 0)` instead of `self.FireIntervalMS(a, nowMS)` directly.
   - `fireWave` now uses callback `ar` parameter and checks `if ar.Finished() { return }` at entry.

---

## Fixes Applied

All Go-level fixes above are applied in [`server-go/internal/domain/tanks/laclongquan.go`](file:///opt/project/BangBang_Offline/server-go/internal/domain/tanks/laclongquan.go) and covered by end-to-end tests via `arena.HandleInput` + `ShiftAll` in [`server-go/internal/domain/tanks/laclongquan_parity_test.go`](file:///opt/project/BangBang_Offline/server-go/internal/domain/tanks/laclongquan_parity_test.go).

---

## Shared-File Issues (Deferred to Phase 3)

1. **`accept_water_reclip` missing in `arena.TankActor` (`server-go/internal/domain/arena/actor.go`) and `thuytinh.go`**
   - Python (`laclongquan_actions.py:175` via `melee_common.py:45-66`) continues `lac_dash` when `ThuyTinh` places a water wall and clips the in-flight dash motion (`water_motion_reclip`), instead of calling `self.interrupt(now)`.
   - In Go, `arena.TankActor` lacks `WaterMotionReclip` and `thuytinh.go:363-370` does not record the reclip lineage, so `cur.Motion != cast.motion` in `laclongquan.go:273` interrupts the dash whenever ThuyTinh's water wall re-clips it.
2. **`kit_helpers.go:52` `emitMoveScene` sets `Direction: 0` instead of `Direction: 8`**
   - Python `combat_protocol.move_event` hardcodes `direction=8`. `laclongquan.go` now bypasses `emitMoveScene` directly so it emits `Direction: 8` without modifying `kit_helpers.go`.
3. **`piercingStep` in `factory.go:405` runs `a.CheckAbsorbed` and `factory.go:485` distinguishes water-wall vs static-wall `ExpiredBullets`/`BlownBullets`**
   - Python `melee_common.piercing_step` does not call `check_absorbed` and uses `blown_bullets` for any `wall is not None`.
4. **`actor.go:3497` (`MsgCBattleSkill`) truncates `Start` via `int(pos.X)` instead of `pycompat.Round(pos.X)`**.

---

## Known Python Bugs (ADR-0005)

1. **`lac_wave` does not apply `0.5x` structure multiplier**
   - `laclongquan_actions.py:223-235` deals full `2.16x` / `3.68x` damage to `map_turret` and `base`, whereas `_water_hit`, `lac_dash`, and R (`slot == 10`) all multiply damage by `0.5` against `map_turret`/`base`. Ported faithfully to Go (`fireWave` deals full `2.16x` / `3.68x`).
2. **`387313` AP buff uses `AttrBonus` offset on attr `5`**
   - `BuffTemplate_table.xml` gives `387313` `nTypeParam=1` (affecting both `iAttack` and `iEgAtk`), and `laclongquan_actions.py:57-58` cancels the `iEgAtk` portion by subtracting `0.05 * stacks` when `5 in attributes`. Ported faithfully in `LacLongQuanBehavior.AttrBonus`.

---

## Skill Description vs Python Discrepancies

1. **R (`387401`) slow percentage**: `SkillTemplate 387401` `szDesc` states "降低其移动速度和攻击速度**50%**" (50% move & attack speed slow), whereas `BuffTemplate 387402` and `387404` (`fEffectValA="-0.4"`, `szBuffDesc="...40%"`) and Python/Go apply **40%** slow.
2. **E (`387201` / `387231`) range & speed**: `SkillTemplate 387201` and `387231` list `iRange=240, iSelectRange=240` for both stages, whereas Python/Go use `distance=192, speed=480` for stage 1 (`387201`) and `distance=240, speed=600` for stage 2 (`387231`).
3. **E2 (`387231`) stun duration**: `SkillTemplate 387231` `szDesc` says "眩晕**1.5秒**" (1.5s), whereas `SkillTemplate 387201` `szDesc` and `BuffTemplate 387210` (`iPersistTime=1000`) and Python/Go stun for **1.0s**.
4. **E2 (`387251`) slash radius**: `SkillTemplate 387251` lists `iRange=192, iSelectRange=192`, whereas Python/Go hit radius `168`.
5. **Space (`387301` `szDesc2`) stack threshold**: `SkillTemplate 387301` `szDesc2` says "命中**5**次会增强咆哮怒涛威力", whereas `szDesc`, `BuffTemplate 387354`, and Python/Go enhance at **4** stacks (`>= 4`).
6. **Space wave (`387321` / `387331`) duration, damage & slow**: `SkillTemplate 387321`/`387331` `szDesc` mention a **10s** window and **40%** slow on enhanced first hit (with `387321` listing `206%/349%/196%`), whereas `SkillTemplate 387301` `szDesc`, `BuffTemplate 387337` (`-0.6`), and Python/Go use an **8s** form window, **60%** slow (`387337`) on enhanced first hit, and `216% / 368% / 216%`.
7. **`iDeadExist='1'` on `387405` / `387101` / `387102` / `387303` / `387316`**: `BuffTemplate_table.xml` sets `iDeadExist='1'` on these buffs, while both Python `handle_death` and Go `handleDeath` remove active buffs on death.
