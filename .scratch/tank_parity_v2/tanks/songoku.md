# Tank Parity Review v2 — Songoku (`tank_songoku`, `10000042`)

- **Tank ID**: `10000042` (`Songoku`)
- **Python Oracle**: `server/domain/actions/songoku_actions.py` (`SongokuActions`)
- **Go Implementation**: `server-go/internal/domain/tanks/songoku.go` (`SongokuBehavior`)
- **Go Tests**: `server-go/internal/domain/tanks/songoku_parity_test.go`
- **XML Reference**: `TankBaseTemplate_table.xml` (`10000042`), `SkillTemplate_table.xml` (`316100`, `316101`, `316201`, `316301`), `BuffTemplate_table.xml` (`316131..316133`, `316141`, `316201`, `316213`, `316302`, `316311..316314`, `316321..316324`, `316331..316334`), `EffectTemplate_table.xml` (`316100`, `316121..316135`, `316201`, `316211..316213`, `316301..316303`, `316311`, `316321`, `316331`)

---

## 1. Function Parity Table

| Python (`SongokuActions`) | Go (`SongokuBehavior`) | Status (pre-fix) | Notes |
|---|---|---|---|
| `SLOTS` (`{0: 316100, 1: 316201, 2: 316301}`) | `songokuSlots` | `match` | Slot-to-skill mapping matches. |
| `__init__` | `NewSongokuBehavior`, `OnSpawn` | `diff` | `OnSpawn` pops slot `10` before nil-checking `self.Cooldowns` and iterates `songokuSlots` map (`range map`) when initializing cooldown slots. |
| `_cooldown` | `CooldownPacket`, `emitCD` | `match` | Encodes `1572` with `count=-1`, `end=CooldownEnd(slot)`, `next_charge=0`, `owner=self.ID`; `executeCast` emits `CooldownPacket` when `ActiveCaster == self`. |
| `_count` | `countNearby` | `diff` | Go only checks `!ac.IsNPC`, missing `!ac.IsSummon && !ac.IsMapObject && !ac.IsBase && !ac.IsRobo && ac.NPCTemplateID == 0` for Python's `not a.info.get('npc_template')`. |
| `_form` | `formIdx` | `match` | Scans `316311..316314` in ascending order, returning `0..3` or `-1`. |
| `attr_bonus` | `AttrBonus` | `match` | Subtracts `1`, `1.1`, `1.3`, `1.5` for `attr == 5` when transformed so XML `316311..316314` acts as outgoing multiplier via `power()` rather than additive EN%. |
| `_power` | `power` | `match` | Multiplies `CombatStat("iEgAtk")` by `2`, `2.1`, `2.3`, `2.5` when transformed, else `1x`. |
| `on_spawn` | `OnSpawn` | `match` | Resets `nearby = 0`, `teleport = nil`, applies `316141`, queues `stepAura` at `nowMS`. |
| `_aura` | `updateAura` | `match` | Forces `count = 0` during Super Saiyan form; removes old `316130+nearby` if count changed and applies `316130+cnt` when `cnt > 0`. |
| `strip_defenses` | `StripDefenses` | `match` | `TankActor.StripDefenses` removes `DefenseBuff`s (`316311..316334`), then `SongokuBehavior.StripDefenses` calls `RemoveBuffByTemplate` on all 12 IDs and `updateAura`. |
| `interrupt` | `Interrupt` | `match` | Clears `teleport = nil` only when `!self.Alive`; hostile stun/displacement does not cancel queued E teleport. |
| `_event('goku_aura')` | `stepAura` | `match` | 1000ms loop guarded by `cur.Alive && cur.Generation == gen`, re-queues `dueMS+1000`, calls `updateAura`. |
| `_event('goku_teleport')` | `Cast` slot 1 callback | `diff` | Uses `emitMoveScene(..., 0, 5)` (`Direction: 0` instead of `8`), preventing `ImmediatePositions` from converting E blink into `S1554`. |
| `cast` (slot 0) | `Cast` (slot 0) | `match` | Guards (`attack`, `SkillSealed`, `CooldownEnd`, `start != dest`), shoots `316100` (`SchoolEnergy`, `Basic: true`, `Raw: pwr`, `Start: &start`). |
| `cast` (slot 1) | `Cast` (slot 1) | `match` | Range `<= 432`, `!IsUntargetable`, `TeamVisible` for enemies, applies `316201`, queues 1000ms `teleport`. |
| `cast` (slot 2) | `Cast` (slot 2) | `diff` | Filters AoE with `IsUntargetable` instead of `!IsAreaTargetable`; calls `tgt.SetMotion(..., dir=0, ...)` + `emitMoveScene(..., dir=0)` emitting duplicate `MoveEvent`s with `Direction: 0` instead of single `MoveEvent` with `Direction: 8`. |
| *(none)* | `HandlesSlot0Cast` | `extra-in-go` | Required by `actor.go:3558` so `SongokuBehavior.Cast` handles slot 0 (`SchoolEnergy` + `_power`). |

---

## 2. Go-vs-Python Findings (by Severity)

### High
1. **Space AoE target filter uses `IsUntargetable` instead of `!IsAreaTargetable`** (`songoku.go:221`)
   - Python `songoku_actions.py:151` uses `enemies(self, area=True)` (`a.is_area_targetable()`).
   - Go checked `tgt.IsUntargetable(a, nowMS)`, wrongly excluding `AreaWhileUntargetableProvider` targets (e.g., burrowed Stone God) from Space damage, slow (`316302`), and knockback.
2. **Space knockback passes `dir=0` to `SetMotion` and emits duplicate `MoveEvent`s with `Direction: 0`** (`songoku.go:236-240`)
   - `TankActor.SetMotion` (`actor.go:645`) emits a `MoveEvent` with `Start` coordinates whenever `dir != 8`, and `songoku.go` also called `emitMoveScene(a, tgt, intPoint(tgt.Motion.Dest), 720, 1)` (`Direction: 0`).
   - Python `songoku_actions.py:168-170` calls `target._set_motion(origin, dest, 720, now, kind=1)` (no packet) and emits a single `MoveEvent` with `(dest, 720, Direction=8, kind=1)`.
3. **`countNearby` only checks `!ac.IsNPC` instead of all `npc_template` equivalents** (`songoku.go:56`)
   - Python `songoku_actions.py:30` checks `not a.info.get('npc_template')`, which excludes PvE NPCs, map objects/turrets/bases, robos, and summons (all spawn with `npc_template` in Python).
   - Checking `!ac.IsNPC && !ac.IsSummon && !ac.IsMapObject && !ac.IsBase && !ac.IsRobo && ac.NPCTemplateID == 0` ensures summons/map objects/bases/actors with `NPCTemplateID != 0` never grant `愤怒之魂` stacks or inflate Space form tier.

### Medium
4. **E teleport (`goku_teleport`) emits `MoveEvent` with `Direction: 0` instead of `Direction: 8`** (`songoku.go:211`)
   - `emitMoveScene` (`kit_helpers.go:52`) leaves `MoveEvent.Direction = 0`. Python `move_event` packs `Direction = 8` (`<IhhhBB`).
   - `arena.ImmediatePositions` (`packets.go:1131`) only converts `MOVE_SERVER` to `S1554` (`StopMove`) when `kind == 5 && direction == 8 && speed == 0`, so E teleport failed to trigger `ImmediatePositions` conversion.

### Low
5. **`OnSpawn` iterates `songokuSlots` Go `map` and calls `Delete(10)` before nil-checking `self.Cooldowns`** (`songoku.go:95-105`)
   - Replacing `range songokuSlots` with an explicit ordered slice `[]int{0, 1, 2}` removes map iteration non-determinism and puts `Delete(10)` safely inside `if self.Cooldowns != nil`.

---

## 3. Fixes Applied (`server-go/internal/domain/tanks/songoku.go` & `songoku_parity_test.go`)

1. Update `countNearby` to exclude `!ac.IsNPC && !ac.IsSummon && !ac.IsMapObject && !ac.IsBase && !ac.IsRobo && ac.NPCTemplateID == 0`.
2. Update `OnSpawn` to guard `self.Cooldowns.Delete(10)` inside `if self.Cooldowns != nil` and iterate `[]int{0, 1, 2}` deterministically instead of `range songokuSlots`.
3. In E teleport callback (`Cast` slot 1), emit `arena.MoveEvent{Owner: uint32(cur.ID), X: int16(bDest.X), Y: int16(bDest.Y), Speed: 0, Direction: 8, Kind: 5}` directly onto `ar.QueueSceneUpdate().Moves` so `Direction == 8` matches `combat_protocol.move_event` and triggers `ImmediatePositions`.
4. In Space (`Cast` slot 2):
   - Change `tgt.IsUntargetable(a, nowMS)` to `!tgt.IsAreaTargetable(a, nowMS)`.
   - Pass `dir = 8` to `tgt.SetMotion(a, origin, pushDest, 720, 8, 1, nowMS)` and emit a single `arena.MoveEvent{Owner: uint32(tgt.ID), X: int16(destPt.X), Y: int16(destPt.Y), Speed: 720, Direction: 8, Kind: 1}` on `a.QueueSceneUpdate().Moves`.
5. Expand `server-go/internal/domain/tanks/songoku_parity_test.go` to cover:
   - Passive `愤怒之魂` 1000ms aura loop, NPC/summon/map-object exclusion, max 3 stacks (`+20%/40%/60%` fire rate), clearing aura on Space form, and `ShiftAll` pause/resume shifting `stepAura`, `316311..316334`, and `goku_teleport`.
   - E (`316201`) cast guards (range `432`, enemy `TeamVisible`, ally target teleport without damage/stun), survival through hostile stun (`Interrupt` does not cancel E), cancellation on death (`Interrupt` when `!Alive`), and `Direction == 8` `MoveEvent` (`ImmediatePositions` -> `S1554`).
   - Space (`316301`) hitting `AreaWhileUntargetableProvider` (`!IsAreaTargetable` vs `IsUntargetable`), form multipliers (`2x/2.1x/2.3x/2.5x` via `AttrBonus` + `power`, multiplicative with crystals), damage reduction (`316321..316324`), single `MoveEvent` with `Direction: 8` on knockback, `316302` slow, and `StripDefenses` removing `316311..316334` and restoring `316131..316133`.
   - Basic attack (`316100`) dealing `SchoolEnergy` damage scaled by form (`2x..2.5x`) and zero-vector guard (`start == dest`).

---

## 4. Shared-File Issues (Deferred to Phase 3 — Not Edited)

1. **`server-go/internal/domain/tanks/kit_helpers.go:52` (`emitMoveScene`)**:
   - Leaves `arena.MoveEvent.Direction` at `0` instead of `8`, unlike Python `combat_protocol.move_event` (`struct.pack('<IhhhBB', ..., speed, 8, kind)`). Breaks `arena.ImmediatePositions` (`kind == 5 && direction == 8 && speed == 0`) for any tank calling `emitMoveScene(..., 0, 5)`.
2. **`server-go/internal/domain/arena/arena.go:508` (`TeamVisible`)**:
   - Python `bot_ai.team_visible` / `observable` caps sight radius to `600` on map `40` and checks `maya_map.visible_from` (bush stealth) on maps `1` and `40`, and checks `not scout.info.get('npc_template')` (`!scout.IsNPC && !scout.IsSummon && !scout.IsMapObject && !scout.IsBase && scout.NPCTemplateID == 0`), whereas `arena.TeamVisible` always uses `960.0` radius, skips Maya bush visibility, and only checks `!scout.IsNPC`.

---

## 5. Known Python Bugs (ADR-0005 — Faithfully Ported)

1. **Form recast overlap (`songoku_actions.py:36-46, 171-172`)**:
   - If Space (`316301`) is recast while an earlier Super Saiyan form (`316311..316314`) is still active (e.g. via CDR or mode cooldown reset), Python does not remove the previous tier's `31631x/31632x/31633x` buffs before applying the new tier. `_form()` picks the lowest active template ID in `316311..316314`, while `attr_bonus` only subtracts that one tier's EN% even though both `201` buffs remain active. Ported identically in Go.

---

## 6. Skill Description vs Python Discrepancies

1. **`[316100] 龟派气功` damage type & flat burst (`SkillTemplate_table.xml` / `EffectTemplate_table.xml` vs `songoku_actions.py:138`)**:
   - `SkillTemplate_table.xml` describes `316100` as `伤害类型：无 / 普通炮弹，基础属性伤害`, while `EffectTemplate_table.xml` `[316100]` specifies `iHarmType=2` (energy), `iBurstHarm=99`, and `nBuildingAmend=75`.
   - Python deals `school='energy'` basic damage with `_power(now)` (`iEgAtk` * form multiplier), without `+99` flat burst harm and without 25% building damage reduction.
2. **`[316301] 赛亚之怒` 25% building damage reduction (`SkillTemplate_table.xml` vs `songoku_actions.py`)**:
   - XML `szDesc` states `对建筑造成的伤害降低25%`, and `EffectTemplate` `316100` has `nBuildingAmend=75`. Python `songoku_actions.py` applies no building-damage reduction on basic attacks, E, or Space.
3. **`[316301] 赛亚之怒` form damage bonus vs EN% (`BuffTemplate_table.xml` `316311..316314` vs `songoku_actions.py:41-52`)**:
   - Native `BuffTemplate` rows use `nEffectType=201, nTypeParam=5` (`+100%/110%/130%/150%` iEgAtk). Python explicitly cancels this in `attr_bonus` and applies `(2x, 2.1x, 2.3x, 2.5x)` multiplicatively in `_power(now)` as an outgoing damage multiplier.
4. **`[316301] 赛亚之怒` tier source & `[316101] 愤怒之魂` suppression during form (`SkillTemplate_table.xml` vs `songoku_actions.py:61, 150`)**:
   - XML `316301` ties Super Saiyan tier to `愤怒之魂` stack count (`0/1/2/3`), whereas Python evaluates `self._count(now)` directly at cast time (before knockback) and clears `316131..316133` (`count = 0`) while transformed.
5. **`[316201] 瞬间移动` flat burst (`EffectTemplate_table.xml` `316211` vs `songoku_actions.py:104`)**:
   - XML `316211` includes `iBurstHarm=20`, which Python omits (dealing `cast['power'] * 2`).
