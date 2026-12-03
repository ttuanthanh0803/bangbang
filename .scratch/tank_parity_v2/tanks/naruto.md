# Tank Parity Review: Naruto (`10000044`, `NarutoActions`)

- **Key**: `tank_naruto`
- **Tank ID**: `10000044`
- **Python Oracle**: `server/domain/actions/naruto_actions.py`
- **Go Implementation**: `server-go/internal/domain/tanks/naruto.go`
- **Go Tests**: `server-go/internal/domain/tanks/naruto_parity_test.go`

---

## 1. Function Parity Table

| Python (`NarutoActions`) | Go (`NarutoBehavior`) | Status | Notes |
|---|---|---|---|
| `SLOTS`, `__init__` | `narutoSlots`, `NewNarutoBehavior` | `diff` | `syncCooldownSlots` iterates Go map; `assists`/`eHits` used raw `int64` instead of `arena.Deadline` |
| `_cooldown` | `CooldownPacket`, `emitCD` | `match` | Slot 0 overrides to `318211` while `shots > 0 && HasBuff(318201)` |
| `_resource` | `resource`, (`AddResource` missing) | `diff` | Missing `arena.ResourceProvider` (`AddResource`); checked `InStasis` instead of `NoelBoxID != 0` |
| `on_spawn` | `OnSpawn`, `stepEnergy` | `match` | Resets MP/state, applies `318101..318103`, starts 3000ms chakra tick |
| `remove_buff` | `RemoveBuff` | `match` | Resets `shots = 0` and emits slot 0 cooldown change when `318201` removed |
| `_deal` | `deal` | `diff` | Checked `!target.IsNPC` instead of excluding `IsSummon`, `IsMapObject`, `NPCTemplateID != 0` |
| `on_target_death` | `OnTargetDeath` | `diff` | Checked `target.IsNPC` instead of also excluding `IsSummon`, `IsMapObject`, `NPCTemplateID != 0` |
| `_speed` | `SpeedOverride` | `match` | Returns `0, true` while `ready != nil` |
| `blocked` | `Blocked` | `match` | Blocks while `ready != nil \|\| dash != nil` |
| `interrupt` | `Interrupt` | `match` | Cancels `ready` (5s CDR'd CD + S1583) and `dash` (removes `318416`), syncs speed |
| `on_control` | `OnControl` | `match` | Interrupts `ready` on effect types `30, 35, 66` |
| `update` | `Update` | `diff` | Interrupts `ready` if slot 2 sealed; missing pruning of expired `assists`/`eHits` |
| `_basic_hit` | `basicHit` | `diff` | MP drain skipped `ResourceProvider`, checked `InStasis` instead of `NoelBoxID == 0` |
| `_vortex` | `vortex` | `diff` | Evaluated `Dist <= 144` upfront via `areaEnemyTargets` instead of inside AoE loop |
| `_flight` | `HandleFlight` | `diff` | `318301` missing `IsUntargetable` check, missing water-wall block (`WaterWallRects`), missing `proj.Pos = end` |
| `_event('naruto_energy')` | `stepEnergy` | `match` | +10 chakra every 3000ms if alive and same generation |
| `_event('naruto_space')` | `Cast` case `2` callback | `diff` | Missing `cur.Generation != ready.generation` guard |
| `_event('naruto_vortex')` | `stepVortex` | `diff` | Evaluated `Dist <= 144` upfront via `areaEnemyTargets` instead of inside AoE loop |
| `_event('naruto_dash')` | `stepDash` | `diff` | Missing `IsUntargetable` check, duplicate `EncodeStopMove`, duplicate `MoveEvent` (`dir=0`), missing `ShiftDeadlines` |
| `cast` | `Cast` | `diff` | Slot 10 `SetMotion` passed `dir=0` instead of `8` (duplicate `MoveEvent`) and leaked `RegisterDeadline(&dash.previous)` |
| `tank_actions.cleanse` | `OnTargetCleanse` | `match` | Clears `eHits` entries for cleansed `(target.ID, target.Generation)` |
| *(missing)* | `ShiftDeadlines` | `missing-in-go` | Needed to shift `assists`, `eHits`, and `dash.previous` on `Arena.ShiftAll` |

---

## 2. Go-vs-Python Findings

### High
1. **Missing `IsUntargetable` check in `HandleFlight` (`318301`)**: `naruto.go:363-366` only filtered `!tgt.Alive || tgt.Camp == self.Camp`, omitting `tgt.IsUntargetable(a, stepNow)`. Python `enemies(self)` skips untargetable actors (`IsUntargetable`).
2. **Missing water-wall blocking (`_water_blocked_flight`) for `318301`**: Python `battle_runtime.py:449-480, 577-595` stops `318301` at water walls (`wall_due`) and expires the bullet without detonating the vortex unless an enemy contact occurred earlier along the segment. `naruto.go:349-400` ignored `a.WaterWallRects` for `318301`.
3. **Missing `IsUntargetable` check in `stepDash` (`318401`)**: `naruto.go:525-528` only filtered `!tgt.Alive || tgt.Camp == cur.Camp`, omitting `tgt.IsUntargetable(ar, dueMS)`.

### Medium
4. **Missing `arena.ResourceProvider` (`AddResource`), wrong stasis check (`InStasis` vs `NoelBoxID != 0`), and MP drain mismatch in `basicHit`**:
   - Python `NarutoActions._resource` only suppresses resource changes when `noel_box` is set (`NoelBoxID != 0`), not during `DoraTravel` or buff `357402`.
   - `NarutoBehavior` did not implement `arena.ResourceProvider` (`AddResource`), breaking external grants/drains (Doraemon, TimeGoddess, Medusa, Athena).
   - `basicHit` MP drain (`MedusaActions._drain_mp`) did not call `target.Behavior.(arena.ResourceProvider)` and checked `!target.InStasis(nowMS)` instead of `target.NoelBoxID == 0`.
5. **Duplicate `MoveEvent` on Rasengan dash & retreat (`naruto.go:493, 566`)**: Passing `dir = 0` to `SetMotion` causes `SetMotion` to emit a `MoveEvent` at `startPt`, in addition to `emitMoveScene` at `dest`. Passing `dir = 8` matches Python `_set_motion` + `_move_event`.
6. **Duplicate `EncodeStopMove` on Rasengan impact (`naruto.go:538, 543`)**: `StopPositionAt(..., true)` already emits `EncodeStopMove`, followed by another `EncodeStopMove` on line 543. Passing `false` to `StopPositionAt` keeps Python's single `StopMove` after `removeBuffIDs(318416)`.
7. **Missing `ShiftDeadlines` (`arena.DeadlineShifter`) + raw `endMS` timestamp + `a.RegisterDeadline(&dash.previous)` leak**:
   - `assists` (`+5000ms`) and `eHits` (`+1500ms`) were not shifted on `Arena.ShiftAll(deltaMS)`.
   - `narutoHitMark.endMS` used the forbidden `"ms"` suffix checked by `arena.ValidateNoUnregisteredTimeFields`.
   - `a.RegisterDeadline(&dash.previous)` accumulated stale pointers in `a.Deadlines` on every R cast.
8. **Summon / map-object exclusion in `deal` and `OnTargetDeath` (`naruto.go:173, 182`)**:
   - Python checks `not target.info.get('npc_template')`, which excludes summons (`IsSummon`), map objects (`IsMapObject`), and `NPCTemplateID != 0`, not only `IsNPC`.

### Low
9. **Non-deterministic map iteration in `syncCooldownSlots` (`naruto.go:89`)**: Iterates `range narutoSlots` map when inserting into `Cooldowns` `OrderedMap`.
10. **AoE re-entrancy distance check in `vortex`, `stepVortex`, `stepDash` (`naruto.go:313, 329, 545`)**: Python collects `enemies(area=True)` and evaluates `math.dist(...) <= 144` inside the loop.
11. **`Update` pruning & generation guards & `proj.Pos` update**: Prune expired `assists`/`eHits` in `Update`, check `cur.Generation` in `naruto_space` and `stepDash` callbacks, and set `proj.Pos = end` in `HandleFlight` (`318301`).

---

## 3. Fixes Applied
- Added `isNarutoNPCTarget` helper (`IsNPC || NPCTemplateID != 0 || IsSummon || IsMapObject`) in `deal` and `OnTargetDeath` to match Python `not target.info.get('npc_template')`.
- Implemented `AddResource` (`arena.ResourceProvider`) and changed `resource` stasis guard from `InStasis` to `NoelBoxID != 0` (matching Python `noel_box`).
- Updated `basicHit` MP drain to dispatch through `arena.ResourceProvider` when implemented or `NoelBoxID == 0` fallback.
- Replaced raw timestamps in `assists` and `narutoHitMark.end` with `arena.Deadline`, removed `a.RegisterDeadline(&dash.previous)`, and implemented `ShiftDeadlines(deltaMS int64)` (`arena.DeadlineShifter`).
- Added `IsUntargetable` check, water-wall blocking (`WaterWallRects`), and `proj.Pos = end` update to `HandleFlight` (`318301`).
- Added `IsUntargetable` check to `stepDash`, changed `StopPositionAt(..., true)` to `false` (avoiding duplicate `EncodeStopMove`), and passed `dir = 8` to `SetMotion` in `Cast` slot 10 and `stepDash` retreat (avoiding duplicate `MoveEvent`).
- Matched Python `enemies(area=True)` + per-target `Dist <= 144` check inside `vortex`, `stepVortex`, `stepDash` loops.
- Made `syncCooldownSlots` iterate `narutoSlotOrder` (`[]int{0, 1, 2, 10}`), pruned expired `assists`/`eHits` in `Update`, and checked `cur.Generation` in `naruto_space` and `stepDash` callbacks.
- Added/updated regression tests in `server-go/internal/domain/tanks/naruto_parity_test.go`: `TestNarutoBehaviorCapabilitiesAndCrystalCDR`, `TestNarutoCleanseTargetObserver`, `TestNarutoResourceProviderAndStasisParity`, `TestNarutoE4HitTrueDamageShiftAllAndMPDrain`, `TestNarutoSpaceWaterWallAndUntargetableParity`, `TestNarutoRasenganPacketsUntargetableAndSummonFilter` (all passing).

---

## 4. Shared-File Issues (Deferred to Phase 3)
- None identified in `arena/` or `kit_helpers.go` or `factory.go` affecting Naruto (`actor.go` `OnControl` special-silence list intentionally matches `tank_actions.py:695-698`, and `borrowed_e_rules.go` already configures `10000044`).

---

## 5. Known Python Bugs (ADR-0005)
- `NarutoActions._event('naruto_dash')` (`naruto_actions.py:318-327`) does not re-check `self.alive` after the AoE damage loop before setting the retreat motion, so if reflected/thorns damage kills Naruto during impact, `_set_motion` still runs (matching `self._set_motion` behavior). Ported faithfully.
- `NarutoActions._vortex` and `_event('naruto_vortex')` do not check `self.arena.pk['finished']` inside the AoE loop (unlike `naruto_dash:306`). Ported faithfully.

---

## 6. Skill Description vs Python Discrepancies
1. **Passive `318101` (`人柱力`) vs `318401` (`螺旋丸`) passive text & Python implementation**:
   - `SkillTemplate[318101].szDesc` states basic attacks deal extra `5%` of target/self max MP damage and kill/assist heals `15%` max HP + grants `+125%` AS / `+35%` MS / `+25%` physical attack for `10s`.
   - `SkillTemplate[318401].szDesc` and `BuffTemplate[318111..318117]` instead specify: `+10` chakra per `3s`, basic hits steal `5` MP into chakra and reduce skill CDs by `5%`, and kill/assist grants `+50` chakra plus `5s` Nine-Tails buffs (`318111..318117`: `+100%` AS, `+100%` MS, `+50%` basic damage & lifesteal, `-25%` CC duration).
   - Python (`naruto_actions.py`) implements the `318401` passive + `BuffTemplate[318111..318117]` (and does NOT deal `5%` max MP bonus damage or heal `15%` max HP). Go matches Python.
2. **Skill `318201` (`分身四连弹`) `szDesc2`**:
   - `szDesc2` mentions "提升移动速度" (increase move speed), whereas `szDesc` and `BuffTemplate[318202]` grant `50%` damage reduction for `2.5s` with no speed buff. Python applies `318201` + `318202` (no speed buff); Go matches Python.
3. **Skill `318401` (`螺旋丸`) `szDesc` placeholder**:
   - `szDesc` displays `#PH_196_IC#` physical damage; Python uses `1.96 * power`. Go matches Python.
