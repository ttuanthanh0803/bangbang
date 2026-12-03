# Thor (`10000039` / `ThorActions`) 3-Way Parity Review Report

- **Oracle**: `server/domain/actions/thor_actions.py` (`ThorActions`)
- **Go Implementation**: `server-go/internal/domain/tanks/thor.go` (`ThorBehavior`)
- **Go Tests**: `server-go/internal/domain/tanks/thor_parity_test.go`
- **XML Reference**: `TankBaseTemplate_table.xml` (`10000039`), `SkillTemplate_table.xml` (`313100`, `313101`, `313201`, `313211`, `313301`, `313401`), `BuffTemplate_table.xml` (`313101`, `313121`, `313131`, `313132`, `313133`, `313312`, `313412`), `EffectTemplate_table.xml` (`313100`–`313412`), `PropsTemplate_table.xml` (`313302`, `313401`, `313402`)

---

## 1. Function Parity Table

| Python (`ThorActions`) | Go (`ThorBehavior`) | Status | Notes |
|---|---|---|---|
| `SLOTS = {0: 313100, 1: 313201, 2: 313301, 10: 313401}` | `thorSlots` | match | Exact slot-to-skill mapping |
| `__init__` | `newThorBehavior` | match | `eCount = 2`, `ready = nil`, `eNextCharge` inactive |
| `_cooldown(slot)` | `CooldownPacket` | match | Encodes `1572` with `eCount` / `eNextCharge` for slot 1, `-1` / `0` otherwise, `CooldownEnd(slot)` |
| `on_spawn(now)` | `OnSpawn` | diff | Low: Go does not initialize `SkillID` on `{0, 1, 2, 10}` in `Cooldowns`, and lacks `t.borrowed` guard |
| `update(now)` | `Update` | diff | High: missing `t.borrowed` guard around `syncECharge` / `emitCD` when Kakashi runs `donor.Update` |
| `blocked(action, now)` | `Blocked` | match | Returns `t.ready != nil` (called after base `TankActor.Blocked`) |
| `interrupt(now)` | `Interrupt` | match | Clears `ready`, sets slot 2 CD to `now + SkillCooldown(10000, 2)`, emits `S1583` (`313301`) + `S1572` |
| `_hit(target, raw, now, periodic=False)` | `hitTarget` | diff | High: missing `t.borrowed` isolation (`energy_hit` in `borrowed_e_rules.py:261`); Medium: `removeBuffIDs` unconditionally calls `RemoveBuffByTemplate` when `313131`/`313132` are absent |
| `_field(pos, power, now)` + `_event('thunder_field'/'thunder_end')` | `spawnField` | match | Spawns `313302`, ticks at +900/1800/2700/3600ms (0.85 * power, `313312` slow) even if owner died, removes at +4000ms |
| `_event('hammer_cast')` | `Cast` slot 2 queued closure | match | 150ms windup, checks `t.ready == cast && cur.Alive && cast.generation == cur.Generation`, shoots `313301` (`1.7 * power`) |
| `_event('thor_visual_remove'/'thunder_strike')` | `Cast` slot 10 queued closures | match | `313401` removed at +500ms, `313402` removed at +600ms; hits enemies within 120px (`2.29 * power`) + `313412` stun |
| `_flight(flight, now)` | `HandleFlight` | match | Custom flight for `313201`/`313211` (homing + retarget `S1562` + up to 5 bounces within 336px at 0.75x) and `313301` (192px AoE + field on contact or expiry) |
| `cast(slot, start, dest, target_id, now)` | `Cast` | diff | High: slot 1 calls `syncECharge` even when `t.borrowed == true` |
| *(Guild 3300 `e_next_charge`)* | *(missing)* | missing-in-go | High: `ThorBehavior` does not implement `arena.ENextChargeReducer` (`ReduceENextCharge`) |
| *(Kakashi `borrowed_e_rules`)* | *(missing)* | missing-in-go | High: `ThorBehavior` does not implement `arena.BorrowableBehavior` (`SetBorrowedMode`) or `arena.DeadlineShifter` (`ShiftDeadlines` when `borrowed`) |

---

## 2. Go-vs-Python Findings

### High
1. **Missing `BorrowableBehavior` (`SetBorrowedMode`) & `DeadlineShifter` (`ShiftDeadlines`)**:
   - Python `server/domain/battle/borrowed_e_rules.py:261` overrides Thor's `_hit` with `energy_hit` when Kakashi (`10000055`) borrows Thor's E (`313201`), and `server-go/internal/domain/tanks/borrowed_e_rules.go:80` registers `10000039: {CustomOverrides: []string{"_hit:energy_hit"}}`.
   - `ThorBehavior` did not implement `SetBorrowedMode(bool)`. As a result, when Kakashi borrows Thor's E:
     - `hitTarget` still deals Thor's passive 3% `MaxHP` true damage and applies `313131`/`313132`/`313133`/`313121` marks/stun.
     - `Cast` (`slot == 1`) calls `t.syncECharge(self)` which mutates Kakashi's host slot 1 `CooldownSlot.Charges` and `NextCharge`.
     - `Update` emits Thor's `S1572` cooldown packet (`emitCD`) and calls `syncECharge` on Kakashi.
     - `eNextCharge` on the borrowed donor is not registered via `OnSpawn`, so `ShiftDeadlines(deltaMS)` is needed when `t.borrowed` is true.
2. **Missing `arena.ENextChargeReducer` (`ReduceENextCharge`) for Guild Skill 3300**:
   - Python `server/domain/battle/guild_combat.py:289-291` reduces `actor.e_next_charge = max(now, actor.e_next_charge - 10000)` on Guild skill 3300.
   - Go `server-go/internal/domain/arena/guild_combat.go:630-645` checks `actor.Behavior.(ENextChargeReducer)`. Because `ThorBehavior` did not implement `ReduceENextCharge` and `syncECharge` copies `t.eNextCharge` by value to `cs.NextCharge`, Guild skill 3300 mutated only a detached copy on `cs.NextCharge` without advancing `t.eNextCharge` or refilling Thor's E charge.

### Medium
3. **Unconditional `removeBuffIDs` in `hitTarget` (`thor.go:126`)**:
   - Python `thor_actions.py:68-70` checks `if target.has_buff(template, now):` before calling `target.remove_buff(template, now)` for `313131` and `313132`.
   - Go called `removeBuffIDs(a, target, nowMS, 313131, 313132)` unconditionally, which invokes `RemoveBuffByTemplate` even when neither buff is active (spurious `BuffVersions` increments and `SyncSpeed` calls).

### Low
4. **`OnSpawn` / `syncECharge` slot metadata**:
   - `OnSpawn` only synced slot 1 charges and did not populate `SkillID` on `Cooldowns` slots `{0, 1, 2, 10}` (leaving `cs.SkillID == 0` until first cast). `syncECharge` also reallocated `&combatmath.Charges` on every call.

---

## 3. Fixes Applied
1. Added `borrowed bool` to `ThorBehavior` and implemented `SetBorrowedMode(borrowed bool)` (`arena.BorrowableBehavior`) and `ShiftDeadlines(deltaMS int64)` (`arena.DeadlineShifter` for `t.borrowed && deltaMS != 0`).
2. Implemented `ReduceENextCharge(a *arena.Arena, self *arena.TankActor, deltaMS, nowMS int64) bool` (`arena.ENextChargeReducer`) to advance `t.eNextCharge` (clamped at `nowMS`) and sync slot 1 charges.
3. Isolated `borrowed` mode in `OnSpawn` (no-op), `emitCD` (no-op), `syncECharge` (no-op), and `hitTarget` (only energy `Damage`, skipping 3% true damage and passive marks/stun).
4. Guarded `RemoveBuffByTemplate` for `313131`/`313132` in `hitTarget` with `target.HasBuff(tmpl, nowMS)`.
5. Added `syncCooldownSlots` in `OnSpawn` to populate `SkillID` on slots `{0, 1, 2, 10}` and updated `syncECharge` to reuse `cs.Charges` cleanly.
6. Added comprehensive lifecycle parity tests in `server-go/internal/domain/tanks/thor_parity_test.go`.

---

## 4. Shared-File Issues (Deferred to Phase 3)
- None identified in `arena/` or `kit_helpers.go` / `factory.go` / `borrowed_e_rules.go` for Thor (`10000039`).

---

## 5. Known Python Bugs (ADR-0005)
1. `thor_actions.py:179, 196, 114, 129`: Space hammer (`313301`), Space thunder field (`thunder_field`), and R thunder strike (`thunder_strike`) filter targets with `alive and camp != self.camp` without checking `is_untargetable()` / `is_area_targetable()`, allowing them to hit stealthed (`358902`) enemies (stasis `357402` is still protected inside `damage()`). Ported faithfully in Go.
2. `thor_actions.py:139-238`: Custom `_flight` for E (`313201`/`313211`) and Space (`313301`) omits `wall_contact` and `water_rects`, allowing both projectiles to fly over static and water walls. Ported faithfully in Go.

---

## 6. Skill Description vs Python Discrepancies
1. **`[313301] 雷神之锤` direct/impact damage (`255%` vs `170%`)**:
   - `SkillTemplate_table.xml` `szDesc` states `对直接命中的单位造成造成255%的能量伤害`, whereas `EffectTemplate_table.xml` (`nId=313301`, `fAddVal=1.7`), Python (`thor_actions.py:101`: `cast['power'] * D('1.7')`), and Go (`thor.go:338`: `1.7`) deal `170%` energy damage. Go matches Python.
2. **`[313301] 雷神之锤` cast range (`iSelectRange=600` vs unlimited in-map)**:
   - `SkillTemplate_table.xml` lists `iSelectRange=600`, whereas Python (`thor_actions.py:248-261`) and Go (`thor.go:283-298`) only require `dest` to be inside the map and `start != dest` for slot 2 (only slot 10 enforces `dist(start, dest) <= 600`). Go matches Python.
3. **`[313100] 电能震荡` damage type text (`伤害类型：无` vs energy)**:
   - `SkillTemplate_table.xml` `szDesc` states `伤害类型：无`, whereas `EffectTemplate_table.xml` (`nId=313100`, `iHarmType=2`), Python (`thor_actions.py:267`: `school='energy'`), and Go (`thor.go:306`: `SchoolEnergy`) deal energy damage. Go matches Python.
4. **`[313101] 超能电荷` mark duration (`4000ms` unmentioned in `szDesc`)**:
   - `SkillTemplate_table.xml` `szDesc` omits the mark expiration window, while `BuffTemplate_table.xml` (`313131`, `313132`) sets `iPersistTime=4000` (4s), which Python and Go apply.
