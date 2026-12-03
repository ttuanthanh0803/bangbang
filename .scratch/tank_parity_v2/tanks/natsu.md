# Tank Parity Review Report: Natsu (`tank_natsu`, `10000090`)

- **Python oracle**: `server/domain/actions/natsu_actions.py` (`NatsuActions`)
- **Go implementation**: `server-go/internal/domain/tanks/natsu.go` (`NatsuBehavior`)
- **Go tests**: `server-go/internal/domain/tanks/natsu_parity_test.go`
- **XML references**: `TankBaseTemplate_table.xml` (`10000090`), `SkillTemplate_table.xml` (`365100`–`365801`), `BuffTemplate_table.xml` (`365101`–`365802`), `EffectTemplate_table.xml` (`365100`–`365803`)

---

## Function Parity Table

| Python (`NatsuActions`) | Go (`NatsuBehavior`) | Status | Notes |
|---|---|---|---|
| `__init__` | `newNatsuBehavior` / struct fields | `match` | `powerStacks`, `ready`, `dash`, `aura` |
| `_slot` | `slotSkill` | `match` | `365405` -> `365501` (slot 1), `365406` -> `365601` (slot 10) |
| `_cooldown` | `emitCD` / `CooldownPacket` | `match` | `S1579` when `changed && id==1`, else `S1572` with owner |
| `_slots` | `emitSlots` | `match` | Emits `(changed=true, changed=false)` for slots `1, 10` |
| `on_spawn` | `OnSpawn` | `match` | Applies `365101`, emits `_slots()` (and initializes `Cooldowns` skill IDs) |
| `on_death` | `OnDeath` | `match` | Resets `powerStacks = 0`, `aura = nil` (`Interrupt` already cleared `ready`/`dash`) |
| `blocked` | `Blocked` | `match` | Blocks when `ready != nil \|\| dash != nil` |
| `_speed` | `SpeedOverride` | `match` | Returns `0, true` when `ready != nil \|\| dash != nil` |
| `remove_buff` | `RemoveBuff` | `match` | On `365405`/`365406` removal, emits slot `1`/`10` cooldown updates |
| `_passive` | `passive` | `diff` | Go calls `removeBuffIDs` (`RemoveBuffByTemplate`) on absent stage buffs instead of only active ones; otherwise matches |
| `interrupt` | `Interrupt` | `match` | Emits `S1583` for `ready`, stops dash & removes dash buff, calls `SyncSpeed` |
| `_enemies` | `areaEnemyTargets` (`kit_helpers.go`) | `match` | Alive, enemy camp, `IsAreaTargetable`, `Dist <= radius` |
| `_event` (`natsu_flame`) | `Cast` case `1` queued callback | `match` | `100ms` windup, strip (`<=480`, `<=84`) vs 45° cone (`<=528`), `1.28`/`1.66` energy, `0.3` lifesteal, `365202` + `365503` |
| `_event` (`natsu_arrive`) | `Cast` case `10` queued callback | `diff` | Go queues `natsu_arrive` *after* `applyBuffDur` (reversing same-tick heap order at `now+dur` vs Python) |
| `_event` (`natsu_aura`) | `queueAura` | `match` | 16 ticks every `500ms`, `365801` scene skill, `0.75`/`0.5` energy periodic (`<=120` / `<=240`), `0.03` missing HP heal |
| `cast` (entry & slot 0,1,10,2) | `Cast` | `diff` | Slot 10 calls `SetMotion` with `dir=0` (emits extra `MoveEvent` + wrong `Direction=0` on `SyncSpeed` resume) and pre-rounds `dest` via `clampDistDest` before `SetMotion` |
| `HandlesSlot0Cast`, `IsReady` | `HandlesSlot0Cast`, `IsReady` | `match` | Required arena behavior capability hooks |
| *(deadline shifting)* | `ShiftDeadlines` | `diff` | `aura.end` uses `a.RegisterDeadline` per Space cast (leaks pointers across casts) instead of `ShiftDeadlines` on `NatsuBehavior` |

---

## Go-vs-Python Findings

### High
1. **Slot 10 `SetMotion` passes `dir=0` instead of `dir=8`** (`server-go/internal/domain/tanks/natsu.go:274`)
   - Passing `dir=0` causes `TankActor.SetMotion` (`actor.go:645`) to emit an extra `MoveEvent{X: startPt.X, Y: startPt.Y, Speed: 600, Direction: 0, Kind: 3}` before `emitMoveScene(finalDest, 600, 3)` (`Direction: 8`), AND causes `SyncSpeed` (`actor.go:1757`) to emit `Direction: 0` instead of `8` when resuming the dash tween after `StopMove`.
   - Python (`natsu_actions.py:244,255`) emits no `MoveEvent` from `_set_motion`, emits one `move_event(self.motion[1], 600, 3)` (`direction=8`), and `sync_speed` emits `direction=8`.

### Medium
2. **Slot 10 pre-rounds `dest` via `clampDistDest` before `SetMotion`** (`server-go/internal/domain/tanks/natsu.go:266`)
   - Python (`natsu_actions.py:240-241`) passes unrounded `point_at(start, dest, 336 / math.dist(start, dest))` into `_set_motion` -> `clip_tank_motion`. Pre-rounding in `clampDistDest` can alter boundary clipping or `duration` by 1px/1ms.
3. **Slot 10 same-tick heap order at `nowMS + dur`** (`server-go/internal/domain/tanks/natsu.go:282-290`)
   - Python (`natsu_actions.py:252-253`) queues `'natsu_arrive'` *before* `_buff(self.dash['buff'], now, duration=duration)` (`'unbuff'`), so `'natsu_arrive'` fires first and removes the buff explicitly. Go currently calls `applyBuffDur` before `a.Queue(nowMS+dur, ...)`, causing `'unbuff'` to fire first.

### Low
4. **`passive` calls `RemoveBuffByTemplate` on absent stage buffs & `syncCooldownSlots` iterates map** (`server-go/internal/domain/tanks/natsu.go:76,139-141`)
   - Python only calls `remove_buff` when `(self.id, template) in self.active_buffs`. Go calls `removeBuffIDs` on all 6 stage templates, bumping `BuffVersions` and calling `SyncSpeed` even for absent buffs.
   - `syncCooldownSlots` iterates `natsuSlots` map rather than deterministic slice `[]int{0, 1, 2, 10}`.
5. **Per-cast `RegisterDeadline(&aura.end)` accumulation** (`server-go/internal/domain/tanks/natsu.go:338`)
   - Implementing `ShiftDeadlines(deltaMS int64)` on `NatsuBehavior` shifts `n.aura.end` cleanly on `Arena.ShiftAll` without appending stale pointers on repeated Space casts.

---

## Fixes Applied

1. **`server-go/internal/domain/tanks/natsu.go`**:
   - **Slot 10 `SetMotion` direction & `MoveEvent` direction**: Changed `SetMotion(..., 0, 3, nowMS)` to `SetMotion(..., 8, 3, nowMS)` and emitted `arena.MoveEvent` directly with `Direction: 8, Kind: 3`, eliminating the extra `Direction: 0` `MoveEvent` at `startPt` and aligning `SyncSpeed`'s resumed dash `MoveEvent` direction (`8`) with Python.
   - **Slot 10 unrounded distance clamping**: Replaced `clampDistDest(start, dest, 336)` with `geometry.PointAt(start, dest, 336.0/d)` matching Python `point_at(start, dest, 336 / math.dist(start, dest))` prior to `SetMotion`/`ClipTankMotion`.
   - **Slot 10 same-tick heap order**: Queued `natsu_arrive` at `nowMS+dur` before calling `applyBuffDur` (`365301`/`365601`), matching Python's `seq` order so `natsu_arrive` removes the dash buff before `unbuff` fires.
   - **`passive` & `syncCooldownSlots` & `baseCD`**: Removed only actually present stage buffs from `self.Buffs` instead of calling `RemoveBuffByTemplate` on absent templates; replaced `range natsuSlots` map iteration in `syncCooldownSlots` with deterministic `[]int{0, 1, 2, 10}`; replaced per-cast map literal in `Cast` with `switch slot`.
   - **`ShiftDeadlines`**: Implemented `NatsuBehavior.ShiftDeadlines(deltaMS int64)` to shift `n.aura.end` cleanly on `Arena.ShiftAll` without accumulating pointers in `a.Deadlines`.
2. **`server-go/internal/domain/tanks/natsu_parity_test.go`**:
   - Added `TestNatsuFullLifecycleAndPythonOracleParity` and `TestNatsuEnhancedRDashAndInterruptDeathRespawnShiftAll` verifying `C510`/`C503` wire inputs, `S1579`/`S1572` slot swaps/reverts, `MoveEvent` `Direction=8`, passive stacks & 6s refund + decaying burst, normal & enhanced E/R/Space damage/heal/slow/silence/true-damage values against Python oracle traces, `365403`/`365404` reductions, stun interrupt (`S1583`), death/respawn cleanup, and `ShiftAll`.

---

## Shared-File Issues (Deferred to Phase 3)

1. **`server-go/internal/domain/tanks/kit_helpers.go` (`emitMoveScene`, line 52)**:
   - Leaves `arena.MoveEvent.Direction` as zero-value `0` instead of `8` (whereas Python `combat_protocol.move_event` always packs `direction=8`). Avoided in `natsu.go` by constructing `arena.MoveEvent{..., Direction: 8, Kind: 3}` directly; `kit_helpers.go` left untouched per file boundary.
2. **`server-go/internal/domain/bots/profiles_ai01_20.go` (AI13 Natsu `10000090`)**:
   - Lines `1620` and `2722`: Python `bot_ai13.py` checks `not actor.aura` before recommending slot 2 (`if tank == 10000090 and not actor.aura and ratio(actor) < 0.5` and `if not actor.aura and distance <= 300`), skips choices when `actor.ready` or `actor.dash` is set (`bot_ai13.py:85,112`), and overrides `desired_range` to `160 if actor.aura else 300` (`bot_ai13.py:40-41`). Go AI13 does not check `!actor.HasBuff(365402, nowMS)` (or `aura`) or `ready`/`dash`, nor does it have the `160` vs `300` desired range override.

---

## Known Python Bugs (ADR-0005)

- None requiring divergence; Python behavior is faithfully ported (including `natsu_flame` returning early without damage if `center == cast['dest']` after displacement, and `natsu_arrive` applying `365303` only in enhanced mode rather than `365305`).

---

## Skill Description vs Python Discrepancies

1. **Passive Cooldown Refund & Damage Boost (`365101` vs `365301` / Python)**:
   - `SkillTemplate_table.xml` `[365101]` `szDesc` states: *"魔力叠加至3层时，下一次技能伤害提高并返还该技能8秒冷却"* ("next skill damage increases and refunds 8s cooldown").
   - `SkillTemplate_table.xml` `[365301]` `szDesc`, `BuffTemplate_table.xml` `[365101]`/`[365108]`, and Python `NatsuActions._passive` reduce cooldown by **6s** (`6000` ms) and grant decaying +100% speed & armor (`365109`/`365110`) for 1.5s, with **no** skill damage increase.
2. **Enhanced R (`365601`) Speed & Armor Buffs**:
   - `SkillTemplate_table.xml` `[365601]` `szDesc` states *"使用后自身在3秒内获得40%的加速效果"* ("40% speed boost for 3s"), while `[365301]` says *"自身移动速度和防御提升30%"*.
   - `EffectTemplate_table.xml` (`365604 -> 365605 -> 365303`) and Python `NatsuActions._event` (`natsu_arrive`) apply `(365604, 365303)` when enhanced — granting **+30% speed** (`365303`) for 3s and omitting `365305` (+30% armor).
3. **Enhanced E (`365501`) Silence Buff `iAspect`**:
   - `BuffTemplate_table.xml` `[365503]` (1s silence, `nEffectType=66, fEffectValB=30`) has `iAspect=1` instead of `-1`. Python `tank_actions._buff` still treats it as harmful/CC via `self.camp != target.camp` (so CC immunity & Natsu `365404` 30% CC reduction apply), while `cleanse` checks `iAspect == '-1'` so `365503` is not cleansed in either Python or Go.
