# Hulk (`tank_hulk`, `tank_id=10000034`, `HulkActions` / `HulkBehavior`) 3-Way Parity Review

- **Python Oracle**: `server/domain/actions/hulk_actions.py` (+ `server/domain/battle/tank_actions.py`, `server/domain/battle/melee_common.py`, `server/domain/battle/combat_protocol.py`)
- **Go Implementation**: `server-go/internal/domain/tanks/hulk.go`
- **Go Tests**: `server-go/internal/domain/tanks/hulk_parity_test.go`
- **XML References**: `TankBaseTemplate_table.xml` (`10000034`), `SkillTemplate_table.xml` (`308100`, `308101`, `308201`, `308301`, `308401`, `308501`, `308601`), `BuffTemplate_table.xml` (`308101`, `308102`, `308402`, `308403`, `308502`, `308512`, `308601`-`308604`, `308631`, `308641`), `EffectTemplate_table.xml` (`308100`-`308641`)

---

## 1. Function Parity Table

| Python (`HulkActions`) | Go (`HulkBehavior`) | Status | Notes |
|---|---|---|---|
| `SLOTS` | `hulkSlots` | `match` | `{0: 308100, 1: 308501, 2: 308601, 10: 308401}` |
| `__init__` | `NewHulkBehavior` / `HulkBehavior` | `match` | `ready`, `jump` nil/None |
| `_cooldown(slot)` | `CooldownPacket`, `emitCD` | `match` | `1572` `<IBbQQI` with `count=-1`, `next_charge=0`, `owner=self.ID` |
| `on_spawn(now)` | `OnSpawn` + `syncCooldownSlots` | `diff` | Minor: `syncCooldownSlots` iterated map `hulkSlots`; `OnSpawn` applied buffs before queuing `stepRegen` (low) |
| `_event('hulk_regen')` | `stepRegen` | `match` | Checks `Alive && Generation == gen`, reschedules `+3000ms`, heals `MaxHP * 0.06` |
| `attr_bonus(attributes, now)` | `AttrBonus` | `diff` | Minor: missing `MaxHP > 0` zero-division guard (low) |
| `_speed(now)` | `SpeedOverride` | `match` | Returns `0` while `ready != nil || jump != nil` |
| `blocked(action, now)` | `Blocked` | `match` | Blocks all actions while `ready != nil || jump != nil` |
| `interrupt(now)` | `Interrupt` | `diff` | Calls `emitMoveScene(..., 0, 5)` which leaves `MoveEvent.Direction = 0` instead of Python's `direction = 8` (medium) |
| `update(now)` | `Update` | `match` | Interrupts `ready` when `SkillSealed(a, 1, nowMS)` |
| `on_basic_damage(source, hit, now)` | `OnBasicDamage` | `match` | Requires `Alive && HasBuff(308601)`; heals 3% missing HP, scales remaining CD of slots `(1, 10)` by `round(rem * 0.9)`, applies `308631` & `308641` |
| `cast` (slot 0) | `Cast` (slot 0) + `HandlesSlot0Cast` | `match` | Physical basic shot `308100`, power `iAttack`, `FireIntervalMS` CD |
| `cast` (slot 1) | `Cast` (slot 1) | `match` | Clamps to 408, `MoveDestination`, spawns `308521`, `PrepareDisplacement`, sets `ready`, queues `hulk_jump` at `+100ms`, emits ready scene + `SyncSpeed` |
| `_event('hulk_jump')` | `Cast` slot 1 `+100ms` callback | `diff` | (1) Passes `dir=0` to `SetMotion` causing duplicate bogus `MoveEvent`; (2) `emitMoveScene` leaves `Direction=0` instead of `8`; (3) `applyBuffDur(308502)` runs BEFORE `Queue(dueMS+dur)` for `hulk_land`, inverting same-tick heap order (medium) |
| `_event('hulk_land')` | `Cast` slot 1 landing callback | `match` | Clears `jump`, sets pos/motion/ForcedUntil, removes `308521`, spawns `308522` for `416ms`, AoE `<=168` (`1.55 * power` + `308512`, no stealth filter), removes `308502`, `SyncSpeed` |
| `cast` (slot 2) | `Cast` (slot 2) | `match` | Emits skill scene, queues 8 `hulk_rage_heal` ticks (`+1000..+8000ms`) gated by `Generation` & `BuffVersion(308601)`, applies `308601..308604` |
| `_event('hulk_rage_heal')` | `Cast` slot 2 callbacks | `match` | Checks `Alive && Generation == gen && BuffVersion(308601) == ver`, heals `MaxHP * 0.03` |
| `cast` (slot 10) | `Cast` (slot 10) | `match` | Emits skill scene, AoE `<=192` (`1.63 * power` + `308402`, `308403`, no stealth filter) |
| — | `syncCooldownSlots`, `emitCD` | `extra-in-go` | Helper methods for Go slot/CD initialization & emission |

---

## 2. Go-vs-Python Findings

### Medium
1. **Duplicate bogus `MoveEvent` in `hulk_jump` (`hulk.go:200`)**:
   - `cur.SetMotion(ar, curStart, finalDest, spd, 0, 4, dueMS)` passes `dir = 0`. In `actor.go:645`, `if dir != 8` emits a `MoveEvent` at `startPt` with `Direction: 0, Kind: 4`, and then `hulk.go:204` emits a second `MoveEvent` at `cur.Motion.Dest` with `Kind: 4`.
   - Python (`hulk_actions.py:94`) emits only one `MoveEvent` (`_move_event(self.motion[1], speed, 4)` with `direction=8`).
2. **`MoveEvent.Direction` is `0` instead of `8` in `Interrupt` and `hulk_jump` (`hulk.go:123, 204`)**:
   - Calling `emitMoveScene` (`kit_helpers.go:52`) omits `Direction: 8`. Python's `move_event` (`combat_protocol.py:33`) always encodes `direction = 8`. Additionally, `ImmediatePositions` (`combat_protocol.py:113`) only converts `kind=5, speed=0` stop snaps to `S1554` when `direction == 8`.
3. **Same-tick heap order inversion at `dueMS + dur` between `hulk_land` and `unbuff(308502)` (`hulk.go:206-207`)**:
   - Python (`hulk_actions.py:90, 96`) queues `hulk_land` at `now + duration` *before* calling `self._buff(308502, now, duration=duration)`, so on landing tick `now + duration`, `hulk_land` runs first, removes `308502` after AoE damage/knockup, and `unbuff` becomes a no-op.
   - Go called `applyBuffDur(ar, cur, cur, 308502, dur, dueMS)` *before* `ar.Queue(dueMS+dur, ...)` (`hulk_land`), causing `unbuff(308502)` to fire first (`S1559` emitted prematurely before AoE damage/knockup, and `removeBuffIDs` in `hulk_land` missed the buff and bumped `BuffVersions[308502]`).

### Low
4. **Map iteration & minor ordering/guard in `syncCooldownSlots`, `OnSpawn`, `AttrBonus`**:
   - `syncCooldownSlots` ranged over Go map `hulkSlots`; iterate ordered slice `[]int{0, 1, 2, 10}` instead.
   - `OnSpawn` applied buffs before queuing `stepRegen`; queuing `stepRegen` before `applyBuffIDs` matches Python's `on_spawn` order.
   - `AttrBonus` divided by `self.MaxHP` without checking `self.MaxHP != nil && self.MaxHP.Sign() > 0`.

---

## 3. Fixes Applied

*(Applied in `server-go/internal/domain/tanks/hulk.go` after writing this report)*:
1. Changed `cur.SetMotion(ar, curStart, finalDest, spd, 0, 4, dueMS)` to pass `dir = 8` so `SetMotion` does not emit a duplicate `MoveEvent`.
2. Emitted `arena.MoveEvent` with `Direction: 8` directly in `Interrupt` (`Kind: 5`) and `hulk_jump` (`Kind: 4`).
3. Reordered `hulk_jump` so `ar.Queue(dueMS+dur, ...)` (`hulk_land`) is queued before `applyBuffDur(ar, cur, cur, 308502, dur, dueMS)`, restoring Python's exact same-tick heap order.
4. Iterated `[]int{0, 1, 2, 10}` in `syncCooldownSlots`, queued `stepRegen` before `applyBuffIDs` in `OnSpawn`, and added a `MaxHP > 0` guard in `AttrBonus`.

---

## 4. Shared-File Issues (Deferred to Phase 3)

1. **`server-go/internal/domain/tanks/kit_helpers.go:52` (`emitMoveScene`)**: `emitMoveScene` constructs `arena.MoveEvent` without setting `Direction: 8` (defaults to `0`), diverging from Python `combat_protocol.move_event` (`direction = 8`) and breaking `ImmediatePositions` snap detection (`kind == 5 && direction == 8 && speed == 0`). Worked around locally in `hulk.go` by appending `arena.MoveEvent` with `Direction: 8`.

---

## 5. Known Python Bugs (ADR-0005)

- None observed in `hulk_actions.py`. (Note: Slot 1 landing AoE and Slot 10 AoE iterate `self.arena.actors.values()` without checking `is_area_targetable()`, allowing Hulk's AoEs to hit stealthed enemies; both Python and Go follow this behavior consistently.)

---

## 6. Skill Description vs Python Discrepancies

1. **Legacy Skill IDs `308201` (`震空波`) and `308301` (`死亡践踏`) in `SkillTemplate_table.xml`**:
   - XML contains older skill IDs `308201` (123% damage + 2.5s 30% slow) and `308301` (375% damage + 1s stun, 20s CD), whereas `TankBaseTemplate_table.xml` (`10000034`) and Python `SLOTS` bind `nSkill1(E)=308501`, `nSkill2(Space)=308601`, `nSkill3(Passive)=308101`, `nSkill4(R)=308401`.
2. **Buff `308102` (`BuffTemplate_table.xml`) description vs `nTypeParam=21` & Skill `308401` description**:
   - `BuffTemplate` `308102` `szBuffDesc` mentions "获得吸血效果提高与已失去血量百分比有关" (lifesteal), whereas its actual `nTypeParam=21` and `SkillTemplate` `308401` passive text specify healing received ("受到的治疗效果越高，最多提高50%"). Python and Go both implement `nTypeParam=21` (healing received bonus).
3. **Buff `308604` (`BuffTemplate_table.xml`) stale `szBuffDesc`**:
   - `BuffTemplate` `308604` `szBuffDesc` says "每3秒恢复自身生命上限的6%" (copy-pasted from `308101`), whereas its own `iCoolTime=1000, fFixParam=0.03` and `SkillTemplate` `308601` specify 3% max HP per 1s for 8s. Python and Go both heal 3% max HP per 1s (8 ticks at `+1000..+8000ms`).
