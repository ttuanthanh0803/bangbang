# Parity Review Report: `firegod` (`10000105` / `FireGodActions`)

- **Tank**: `firegod` (`key=tank_firegod`, `tank_id=10000105`, `class=FireGodActions` / `FireGodBehavior`)
- **Python Oracle**: `server/domain/actions/firegod_actions.py` (lines 1–435)
- **Go Implementation**: `server-go/internal/domain/tanks/firegod.go` (lines 1–580)
- **Go Parity Tests**: `server-go/internal/domain/tanks/firegod_parity_test.go` (lines 1–336)
- **Cross-File References Checked**:
  - `server/domain/battle/tank_actions.py` (`380147`, `380401`, `380121..380125`, `burning_count`, `defense_buff`, `restore_hp`, `damage`, `_buff`, `remove_buff`, `sync_speed`, `handle`)
  - `server/domain/battle/battle_runtime.py` (`SUPPORTED_TANKS`)
  - `server/domain/battle/melee_common.py` (`prepare_displacement`)
  - `server/domain/bots/bot_ai07.py` (`10000105`)
  - `server/adapters/persistence/battle_persistence.py` (`10000105`)
  - `server-go/internal/domain/arena/actor.go`, `server-go/internal/domain/arena/arena.go`, `server-go/internal/domain/tanks/kit_helpers.go`, `server-go/internal/domain/tanks/factory.go`
  - `server-go/internal/domain/bots/profiles.go`, `server-go/internal/domain/bots/profiles_ai01_20.go`
  - `data/xmlpack/SkillTemplate_table.xml`, `data/xmlpack/BuffTemplate_table.xml`

---

## 1. Function Parity Table

| Python (`firegod_actions.py`) | Go (`firegod.go`) | Status | Notes |
|---|---|---|---|
| `SLOTS`, `BURNS` | `fireGodSlots`, `fireGodBurns` | `match` | `{0: 380100, 1: 380201, 2: 380301, 10: 380401}`, `380121..380125` |
| `FireGodActions.__init__` | `newFireGodBehavior`, `FireGodBehavior` | `match` | `marks`, `ready`, `jump`, `trail` |
| `(n/a — Go interface)` | `HandlesSlot0Cast`, `IsReady` | `extra-in-go` | Prevents generic slot-0 fallback on reject & exposes ready/jump state to `IsChannelingOrReady` |
| `_melee` | `meleeStage` | `match` | Checks active buffs `380402..380404`, returns `-1` when absent |
| `_cooldown` | `emitCD`, `CooldownPacket` | `match` | Overrides slot `0` skill ID to `380141+stage` during R melee; emits `1579` when `changed && id == 1`, else `1572` |
| `_basic_slot` | `emitBasicSlot` | `match` | Emits `_cooldown(0, True)` then `_cooldown(0)` |
| `on_spawn` | `OnSpawn`, `syncCooldownSlots` | `match` | Applies `380101`, `380102` and emits `_basic_slot()` |
| `remove_buff` | `RemoveBuff` | `match` | Calls `emitBasicSlot` when `380402`/`380403`/`380404` is removed or expires |
| `_valid` | `validMark` | `match` | Checks pointer identity, `Alive`, `targetGen`, `BuffVersion`, deadline (`<=` if `final`, `<` + `HasBuff` otherwise) |
| `burning_count` | `BurningCount`, `burningCount` | `match` | Counts valid marks matching `self.Generation` when `self.Alive` (returns scalar count) |
| `attr_bonus` | `AttrBonus` | `match` | Cancels `380146`'s XML `+0.1` on attr `5` so `DamageBonus` owns the `+10%` per burning target |
| `tank_actions.damage` (`1202`, `1156-1157`) | `DamageBonus` + `actor.go:2429-2440` | `match` | Outgoing `1 + 0.1*cnt`; incoming reduction `min(1, 0.1*cnt)` when `380147` active; `380401` `-50%` basic dmg; `380121..380125` `-30%` heal wound |
| `_enemies` | `areaEnemyTargets` | `match` | Uses deterministic `ActorsInOrder()`, `Alive`, `Camp != self.Camp`, `IsAreaTargetable`, `Dist <= radius` |
| `_burn` | `burn` | `match` | Stasis/`Finished`/`RejectBuff(201)` guard, 100ms stack ICD up to 5, replaces `380121..380125`, 3000ms mark, queues `fire_dot`, applies `380126` + `380127` at 5 stacks, refreshes `380146`/`380147` |
| `_hit` | `hit` | `match` | Energy damage + `_burn` if `HPLoss > 0` |
| `on_target_death` | `OnTargetDeath` | `match` | Pops mark, validates gen/`now <= end`/buff version, spawns `380160+stacks`, queues 300ms `fire_death_blast` |
| `_speed` | `Speed` | `match` | Returns `0` while `ready != nil || jump != nil` |
| `blocked` | `Blocked` | `match` | Returns `true` while `ready != nil || jump != nil` |
| `update` | `Update` | `match` | Interrupts `ready` if slot `1` is sealed |
| `interrupt` | `Interrupt` | `match` | Emits `EncodeInterrupt(id, 380201)` if `ready`; stops jump with `Kind=5, Direction=8, Speed=0`; clears `trail` if `!Alive`; calls `SyncSpeed` |
| `_object` | `a.AddObject` + `a.Queue` | `match` | `380221` (300ms) and `380202` (200ms) |
| `_begin_trail` | `beginTrail` | `match` | Creates 2000ms `trail`, queues `fire_trail` at `+300ms`, applies `380111` |
| `_radial` | `radial` | `match` | `192`px radius, `power * max * (1 - d/384)` energy damage, `380312` if `space && d <= 96`, else `380212` + `fire_slow` (`380213`, `1500ms`) |
| `_event('fire_dot')` | `queueDot` | `match` | 1000ms periodic true damage `power * 0.25 * stacks`, refreshes `380146`/`380147` if `dueMS < end`, cleans up at `end` |
| `_event('fire_confuse_end')` | closure in `burn` | `match` | Applies `380127` (4000ms confuse immunity) if `Alive && gen && version` match `380126` |
| `_event('fire_death_blast')` | closure in `OnTargetDeath` | `match` | Removes `380160+stacks`, deals `power * (1 + 0.25*(stacks-1))` true damage in `168`px |
| `_event('fire_trail')` | `queueTrail` | `match` | Every `300ms` up to `2000ms`, spawns `380144` if moved (`Dist > 0`), schedules `fire_lava` (`+1000ms`, `6000ms` duration) |
| `_event('fire_lava')` | `queueLava` | `match` | Every `1000ms` burns enemies within `72`px; removes `380144` when `dueMS >= end` |
| `_event('fire_takeoff')` | closure in `Cast` | `match` | Checks `ready`/`Alive`/`gen`/`SkillSealed(1)`, sets `jump`, `MoveDestination`, `SetMotion(..., dir=8, kind=4)`, `ForcedUntil`, `380202`, `380203`, `MoveEvent(Kind=4, Dir=8)`, queues `fire_land` at `+550ms` |
| `_event('fire_land')` | closure in `Cast` | `match` | Checks `jump`/`Alive`/`gen`, clears motion/`ForcedUntil`, emits `380211`, `_radial(2.29)`, buffs `380214`/`380215` for `2000ms`, `SyncSpeed` |
| `_event('fire_slow')` | closure in `radial` | `match` | Applies `380213` for `1500ms` if `Alive && gen && version` match `380212` |
| `_event('fire_space')` | closure in `Cast` | `match` | At `+2000ms`, if `Alive && gen`, emits `380311` + `_radial(7.25, space=True)` |
| `cast` | `Cast` | `match` | Slot guards, `start == dest`/`Inside` check for slots `0,1`, cooldowns + CDR, `_begin_trail` on `slot != 0`, slot `0` shoot/3-stage melee (`192`/`192`/`216`, `1.5*power`, `0.75` lifesteal, `0.9` E CD refund), slot `1` E ready, slot `2` Space, slot `10` R shield/buffs |

---

## 2. Go-vs-Python Findings

No functional Go-vs-Python logic discrepancies were found in `server-go/internal/domain/tanks/firegod.go`.

Minor / test-coverage observations:
- **[Low] Packet ordering on `E` displacement handoff (`firegod.go:496` vs `firegod_actions.py:416,435`)**: When `E` (slot 1) unclips an active wall-crossing forced motion, Python returns `handoff` (`stop_move`) at the end of `cast` packets, whereas Go emits `EncodeStopMove` inside `PrepareDisplacement` before `AddObject(380221)` and `CooldownPacket`. Observable final state (`Position`, `Motion`, `ready`, `Cooldowns`) is identical.
- **[Medium — Test Coverage] Missing Python-oracle regression assertions in `firegod_parity_test.go`**: Existing tests did not yet cover:
  1. Normal basic attack `380100` using Energy school (`iEgAtk` vs `iEgArmor`, matching Python `2576.880` on `p2` with `2816` HP).
  2. Exact `R` shield `380413` value (`489.000`), `380401` 50% basic damage reduction, and exact `R` stage-0 melee damage (`358.680`) + 75% lifesteal (`269.010`).
  3. Exact `Space` radial falloff damage (`1390.507` at `dist=76`), `30%` burn healing wound (`1000 -> 700.000`), and `fire_dot` 3-tick sequence (`89.650`, `89.650`, `81.500` on same-tick `+3000ms` expiry, plus lethal `fire_dot` at `+3000ms` triggering `OnTargetDeath` blast).
  4. `E` interrupt by stun (`EffectType=30`) and silence (`EffectType=35`/`66`) during `300ms` ready (`EncodeInterrupt(380201)`), vs silence NOT interrupting `550ms` jump, plus `Blocked` during ready/jump.
  5. `E` slow `380213` lasting `1500ms` (not BuffTemplate `2000ms`), `380213` skipped if `380212` is cleansed, and `380214`/`380215` lasting `2000ms` (not BuffTemplate `3000ms`).
  6. `Respawn` invalidating prior-generation burn marks from `BurningCount` while allowing existing `fire_dot` ticks to finish, and `ValidateNoUnregisteredTimeFields` on active `FireGodBehavior` state.

---

## 3. Fixes Applied

- `server-go/internal/domain/tanks/firegod.go`: No changes needed (already 1:1 with `firegod_actions.py`).
- `server-go/internal/domain/tanks/firegod_parity_test.go`: Added Python-oracle-verified tests covering all items listed in Section 2 above.

---

## 4. Shared-File Issues (Deferred — Not Edited)

1. **`server-go/internal/domain/bots/profiles_ai01_20.go:2296`**: AI07 (`10000105`) melee choice checks `actor.HasBuff(380301, nowMS)` instead of active R melee stage (`380402`/`380403`/`380404`, Python `bot_ai07.py:120` `actor._melee(now) is not None`).
2. **`server-go/internal/domain/bots/profiles.go:178-237` (`BasicRange`)**: Missing `case 10000105` returning `216` when `380404` is active and `192` when `380402`/`380403` is active (`bot_ai07.py:21-24`).
3. **`server-go/internal/domain/bots/profiles.go:260-298` (`DesiredRange`)**: Missing `case 10000105` returning `160` when melee (`380402`/`380403`/`380404`) or `380301` is active, else `330` (`bot_ai07.py:30-31`).
4. **`server/adapters/persistence/battle_persistence.py:531`**: Python reconnect snapshot emits `1579` (`_cooldown(0, True)`) for `10000105` so R's basic-slot swap survives reconnect; Go reconnect/resync does not have an equivalent `EncodeCooldownChg` hook for `10000105`.

---

## 5. Known Python Bugs (ADR-0005)

1. **Duplicate slot-0 `1572` cooldown packet on `R` melee swings (`firegod_actions.py:405,413,435`)**: `remove_buff(380402+stage)` emits `_basic_slot()` (`1579(0)` + `1572(0)`), then `cast` emits `_basic_slot()` again at line 413, and returns `+ [self._cooldown(slot)]` (`1572(0)`) at line 435. Ported faithfully in Go.
2. **Lava trail triggered on all skills, not just R (`firegod_actions.py:380`)**: `self._begin_trail(now, power) if slot else []` triggers the 2s lava trail (`380111`) on `E`, `Space`, and `R` (matching BuffTemplate `380101`), even though SkillTemplate `[380401]` lists the trail under R's passive description. Ported faithfully in Go.

---

## 6. Skill Description vs Python Discrepancies

1. **`[380401]` R melee lifesteal on non-tank units & BuffTemplate text**: SkillTemplate `[380401]` XML says `恢复所造成伤害75%（非坦克单位效果降低50%）` (75% lifesteal, reduced by 50% on non-tank units), and BuffTemplate `380402/380403/380404` XML descriptions say `50%`. Python `firegod_actions.py:401` applies flat `lifesteal=D('.75')` unconditionally with no non-tank reduction.
2. **`[380141/380142/380143]` R melee range and arc**: SkillTemplate XML lists `iRange=168` and `半圆横扫1` (semicircle) for all 3 swings, whereas Python `firegod_actions.py:391-394` uses `192`px semicircle for stages 0–1 and `216`px full 360° circle for stage 2.
3. **`[380100]` Basic attack damage type**: SkillTemplate `[380100]` XML describes `(炮弹)普通炮弹，基础属性伤害` (`nProperty=1`), whereas Python `firegod_actions.py:376,385` uses `iEgAtk` with `school='energy'`.
4. **`[380201]` E buff durations vs `BuffTemplate_table.xml`**: BuffTemplate XML sets `iPersistTime=3000` on `380214`/`380215` and `iPersistTime=2000` on `380213`, while SkillTemplate `[380201]` text states `2秒` and `1.5秒`. Python explicitly passes `duration=2000` and `duration=1500` to match SkillTemplate `[380201]`.
5. **`[380401]` Lava trail attribution**: SkillTemplate `[380401]` places the 2s lava trail under R's passive description, while `BuffTemplate_table.xml` (`380101`, spawn passive) and Python apply it whenever any skill (`E`, `Space`, `R`) is cast.
