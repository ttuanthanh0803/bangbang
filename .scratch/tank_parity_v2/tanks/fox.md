# Tank Parity Report: `fox` (`10000086` / `FoxActions`)

- **Python Oracle**: [`server/domain/actions/fox_actions.py`](file:///opt/project/BangBang_Offline/server/domain/actions/fox_actions.py)
- **Go Implementation**: [`server-go/internal/domain/tanks/fox.go`](file:///opt/project/BangBang_Offline/server-go/internal/domain/tanks/fox.go)
- **Go Tests**: [`server-go/internal/domain/tanks/fox_parity_test.go`](file:///opt/project/BangBang_Offline/server-go/internal/domain/tanks/fox_parity_test.go)
- **XML References**: `TankBaseTemplate_table.xml` (`10000086`), `SkillTemplate_table.xml` (`360100`, `360101`, `360201`, `360401`, `360601`, `360701`), `BuffTemplate_table.xml` (`360101`–`360112`, `360202`, `360203`, `360302`, `360311`, `360602`), `EffectTemplate_table.xml` (`360201`–`360703`), `SceneItem_Templet.xml` (`360303`).

---

## Function Parity Table

| Python (`FoxActions`) | Go (`FoxBehavior`) | Status | Notes |
|---|---|---|---|
| `SLOTS` | `foxSlots` | `match` | `{0: 360100, 1: 360401, 2: 360701, 10: 360201}` |
| `__init__` | `newFoxBehavior` | `match` | `eCount=3, spaceCount=3`, zeroed clocks/ready/foxfire |
| `_cooldown` | `emitCD`, `CooldownPacket` | `diff` | Missing `f.borrowed` guard in `emitCD` / `syncChargeSlots`; `syncChargeSlots` iterates Go map `foxSlots` in random order |
| `on_spawn` | `OnSpawn` | `match` | Registers `eNextCharge`/`spaceNextCharge`, resets `foxfire`/`fireCount`, applies `360101` |
| `_speed` | `Speed` | `match` | Returns `0` when `ready != nil`, else `base` |
| `blocked` | `Blocked` | `match` | Returns `true` when `ready != nil` |
| `interrupt` | `Interrupt` | `match` | Clears `ready`, emits `S1583 (self.ID, 360701)`, clears `foxfire`/`fireCount` if `!Alive`, calls `SyncSpeed` |
| `update` | `Update` | `match` | Interrupts `ready` if slot 2 sealed; refills `eCount`/`spaceCount` up to 3 with `SkillCooldown(6000, -1)` |
| `_fire_visual` | `fireVisual` | `match` | Removes `360102..360112`, applies `tmpl` if non-zero |
| `_stack_fire` | `stackFire` | `diff` | Missing `f.borrowed` guard (`borrowed_e_rules.py` disables `_stack_fire`) |
| `on_bullet_hit` | `OnBulletHit` | `match` | `360201` applies `360202`, `360203`, `stackFire`; `360601` deals `power * 0.8^cnt` energy dmg + `0.5 * power` heal if non-NPC |
| `_flight` (`360401`) | `HandleFlight` | `diff` | Missing water-wall clipping/expiry (`WaterWallRects`); `CheckAbsorbed` only inside `contacts`; missing `syncChargeSlots` after `-300ms` reduction; bubble sort instead of `sort.SliceStable` |
| `_blink_hit` | `blinkHit` | `match` | Radius `168`, checks repeat `360302` from `self.ID` before damage, applies `360302` + (`360311` if repeat), calls `stackFire` |
| `_event('fox_fire')` | `queueFoxFire` | `match` | 400ms interval up to `end`, targets closest visible non-NPC enemy within `480px` (tiebreak `ID`), fires `360601` |
| `_event('fox_blink')` | `Cast` (50ms closure) | `diff` | `emitMoveScene` emits `Direction: 0` instead of `8` (prevents `ImmediatePositions` conversion to `S1554`) |
| `cast` | `Cast` | `diff` | Slot 10 checks distance from `self.PositionAt(nowMS)` instead of `start` (`ptFromInt(req.Start)`) |
| *(cross-cutting)* | `SetBorrowedMode` | `missing-in-go` | Needed for `arena.BorrowableBehavior` (`borrowed_e_rules.py:241`) |
| *(cross-cutting)* | `ReduceENextCharge` | `missing-in-go` | Needed for `arena.ENextChargeReducer` (Guild skill `3300`, `guild_combat.py:289-291`) |

---

## Go-vs-Python Findings

### High
1. **Missing `BorrowableBehavior` (`SetBorrowedMode`)** (`fox.go`):
   - `server/domain/battle/borrowed_e_rules.py:241` (`10000086: ('_stack_fire',)`) and `borrowed_e_rules.go:67` disable `_stack_fire` when Kakashi borrows Fox's E (`360401`).
   - Currently `FoxBehavior` does not implement `SetBorrowedMode(borrowed bool)`, so Kakashi borrowing Fox's E triggers `stackFire` (granting `360102..360106` and firing `360601` foxfires), overwrites Kakashi's slot 1 `CooldownSlot` in `syncChargeSlots`, and emits Fox's `1572` cooldown packets in `emitCD`.
2. **Missing `arena.ENextChargeReducer` (`ReduceENextCharge`)** (`fox.go`):
   - `server/domain/battle/guild_combat.py:289-291` advances `actor.e_next_charge` by `10000ms` when Guild skill `3300` is cast.
   - `server-go/internal/domain/arena/guild_combat.go:629-646` calls `actor.Behavior.(ENextChargeReducer)`. Without it, Guild `3300` only updates `cs.NextCharge` on `CooldownSlot(1)` and never reduces `FoxBehavior.eNextCharge`.
3. **E wave (`360401`) ignores water walls & checks `CheckAbsorbed` too late** (`fox.go:288-364`):
   - In Python `battle_runtime.py:574-595`, `_aquaman_absorbs` checks the full segment before `_flight`, and `_water_blocked_flight` clips `due` to `wall_due = max(previous, min(finish - 1, previous + math.floor((due - previous) * hit)))`, invokes `_flight` at `wall_due` (so targets before the water wall still take damage), and then expires the projectile.
   - Currently `HandleFlight` in `fox.go` skips `a.WaterWallRects(nowMS)` entirely (waves pierce Thủy Tinh water walls) and only calls `a.CheckAbsorbed` inside the `contacts` loop.

### Medium
4. **Space blink `MoveEvent` omits `Direction: 8`** (`fox.go:482` via `kit_helpers.go:52`):
   - Python `combat_protocol.move_event` packs `direction=8` (`NONE`), which `ImmediatePositions` (`direction == 8 && kind == 5 && speed == 0`) relies on to emit `NotifyStopMove (1554)`. `emitMoveScene` leaves `Direction: 0`.
5. **Stale `CooldownSlot(1).NextCharge` after E hit `-300ms` refund** (`fox.go:341-344`):
   - `HandleFlight` updates `f.eNextCharge` and emits `1572` without calling `f.syncChargeSlots(self)`, leaving `CooldownSlot(1).NextCharge` stale until `Update` runs.

### Low
6. **Non-deterministic `range foxSlots` map iteration in `syncChargeSlots`** (`fox.go:56`):
   - Inserts `0, 1, 2, 10` into `self.Cooldowns` (`OrderedMap`) in randomized Go map order instead of deterministic `[0, 1, 2, 10]`.
7. **Minor code parity cleanups** (`fox.go:315-321`, `fox.go:397`):
   - Replace hand-written bubble sort in `HandleFlight` with `sort.SliceStable`.
   - In `Cast(10)`, measure range `480` from `start` (`ptFromInt(req.Start)`) to `target.PositionAt(nowMS)` to match `math.dist(start, target.position_at(now)) > 480`.

---

## Fixes Applied

1. Added `borrowed bool` and `SetBorrowedMode(borrowed bool)` to `FoxBehavior`; guarded `stackFire`, `syncChargeSlots`, and `emitCD` when `f.borrowed` is true.
2. Implemented `ReduceENextCharge(_ *arena.Arena, self *arena.TankActor, deltaMS, nowMS int64) bool` on `FoxBehavior`.
3. Updated `HandleFlight` (`360401`) to:
   - Check `a.CheckAbsorbed` before water/contacts across the step segment;
   - Clip `stepMS`, `start`, `end`, and `proj.Pos` against `a.WaterWallRects(nowMS)` matching `_water_blocked_flight`;
   - Sort `contacts` with `sort.SliceStable`;
   - Call `f.syncChargeSlots(self)` when `f.eNextCharge` is reduced;
   - Expire the projectile when `waterBlocked || nowMS >= finishMS`.
4. Emitted `arena.MoveEvent{Owner: uint32(cur.ID), X: int16(finalDest.X), Y: int16(finalDest.Y), Speed: 0, Direction: 8, Kind: 5}` in Space blink completion so `Direction == 8` matches Python.
5. Replaced `range foxSlots` in `syncChargeSlots` with deterministic slice `[]int{0, 1, 2, 10}` and matched `start`-based `480` range check in `Cast(10)`.

---

## Shared-File Issues (Deferred to Phase 3)

1. `server-go/internal/domain/tanks/kit_helpers.go:52-60` (`emitMoveScene`): omits `Direction: 8` (`MoveEvent.Direction` defaults to `0`), diverging from Python `combat_protocol.move_event` and breaking `ImmediatePositions`.
2. `server-go/internal/domain/tanks/kakashi.go:719-721` & `server-go/internal/domain/tanks/borrowed_e_rules.go:216`: `kakashi.go` passes `refunding=false` for `HandleFlight`, and `borrowed_e_rules.go` checks `self.CooldownEnd(1)` instead of `eNextCharge`, so Fox's borrowed-E `10/6` hit refund does not propagate to Kakashi's slot 1 cooldown.
3. `server-go/internal/domain/arena/actor.go:741-757` (`FreezeCooldowns`): shifts `cs.NextCharge` on `CooldownSlot`, not `FoxBehavior.eNextCharge` / `spaceNextCharge` when held in Noel's box.

---

## Known Python Bugs (ADR-0005)

1. **`_blink_hit` ignores `is_untargetable()` / `is_area_targetable()`** (`fox_actions.py:157-163`): Space start/end AoE hits untargetable enemies within `168px`; ported faithfully in Go.
2. **`_flight` E charge reduction does not immediately increment `e_count` in the same packet** (`fox_actions.py:145-147`): If `-300ms` brings `e_next_charge <= now`, `_flight` emits `S1572` with old `e_count` and `e_next_charge = now`, and the charge refill happens in the subsequent `update(now)` call of `tick(now)`; Go mirrors this order in `Step`.
3. **`_cooldown` emits raw `self.cooldowns[slot]` even when expired** (`fox_actions.py:22-27`): Ported faithfully in Go via `self.CooldownEnd(slot)`.

---

## Skill Description vs Python Discrepancies

1. **Building exclusion on foxfire stacking (`[360201]` passive)**: XML states `伤害对象为建筑无效` (damage to buildings does not stack foxfire), whereas Python `fox_actions.py` calls `_stack_fire` unconditionally on R hit (`360201`, even on 0 damage), E wave hit (`360401`), and Space blink hit (`360701`), including buildings/map_objects.
2. **Non-tank 50% damage penalty on foxfire (`[360201]` passive / `EffectTemplate 360602`)**: XML states `对非坦克单位伤害降低50%`, whereas Python `fox_fire` filters out `npc_template` targets and `on_bullet_hit(360601)` applies no 50% damage penalty for non-tanks.
3. **Foxfire decay rate (`BuffTemplate 360602` vs `[360201]` text)**: Unused `BuffTemplate 360602` has `fEffectValB=0.9` (10% decay), whereas `[360201]` text and Python `fox_actions.py:99` both use 20% multiplicative decay (`0.8^count`).
4. **E wave building damage modifier (`EffectTemplate 360401`)**: XML `EffectTemplate 360401` specifies `nBuildingAmend=50` (50% damage to buildings), whereas Python deals full damage to all targets.
5. **Space blink AoE radius (`SkillTemplate 360701` vs `EffectTemplate 360702`)**: `SkillTemplate 360701` has `iSelectRange=144` while `EffectTemplate 360702` and Python `_blink_hit` use `168`.
