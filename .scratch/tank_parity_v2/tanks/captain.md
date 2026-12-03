# Tank Parity Review: `captain` (`10000031` / `CaptainActions`)

- **Tank ID**: `10000031` (`tank_captain`)
- **Python Oracle**: `server/domain/actions/captain_actions.py` (`CaptainActions`)
- **Go Implementation**: `server-go/internal/domain/tanks/captain.go` (`CaptainBehavior`)
- **Go Tests**: `server-go/internal/domain/tanks/captain_parity_test.go`
- **XML References**: `TankBaseTemplate_table.xml`, `SkillTemplate_table.xml` (`323100`, `323101`, `323111`, `323201`, `323211`, `323301`, `323401`), `BuffTemplate_table.xml` (`323101`–`323104`, `323111`, `323121`, `323122`, `323202`, `323212`, `323301`–`323303`, `323401`, `323402`)

---

## Function Parity Table

| Python (`CaptainActions`) | Go (`CaptainBehavior`) | Status | Notes |
|---|---|---|---|
| `SLOTS` | `captainSlots` | `match` | `{0: 323100, 1: 323201, 2: 323301, 10: 323401}` |
| `__init__` | `NewCaptainBehavior` | `match` | `eCount=2`, `eNextCharge` inactive, `ready=nil` |
| `_cooldown(slot)` | `CooldownPacket`, `emitCD` | `match` | Encodes `S1572` with `eCount`/`eNextCharge` on slot 1, `-1`/`0` on others |
| `on_spawn(now)` | `OnSpawn` | `diff` | Uses `a.RegisterDeadline` instead of `DeadlineShifter`; `stepCommandAura` missing `Refresh: true` |
| `_allies(now, radius)` | `allies` | `diff` | Go uses `!ac.IsNPC` instead of excluding `map_object`/`cow_object`/`totem`; excludes allied Robo/PvE NPCs |
| `_inspire(now)` | inline in `Cast` (`slot != 0`) | `diff` | Missing `Refresh: true` on `323121`/`323122` and missing `!t.borrowed` guard (`borrowed_e_rules.py`) |
| `blocked(action, now)` | `Blocked` | `match` | Returns `base \|\| t.ready != nil` |
| `interrupt(now)` | `Interrupt` | `match` | Clears `t.ready`, sets slot 2 CD to `now + SkillCooldown(10000, 2)`, emits `S1583` + `S1572` |
| `update(now)` | `Update` | `diff` | Refills `eCount` up to 2 using `SkillCooldown(8000, -1)`; needs `!t.borrowed` guard for `syncESlot`/`emitCD` |
| `_event('command_aura')` | `stepCommandAura` | `diff` | Missing `Refresh: true` on `323102`/`323103`/`323104` |
| `_event('courage')` | inline closure in `Cast` (`slot == 2`) | `match` | Guards `t.ready == cast && Alive && Generation == cast.generation`; applies `323301` shield (`7.2 * power`), `323302`/`323303`, and 10×500ms `0.72 * power` decay timers |
| `_event('shield_decay')` | `decayShield` | `match` | Quantizes `max(0, remaining - amount)` to 0.001, removes `323301`+dependents on 0, else updates shield & emits `Shields` + `SyncSpeed` |
| `_flight(flight, now)` | `HandleFlight` | `diff` | Missing `Kind: "bullet"`, `AttackerAP`, `ThroughWalls` parity on return `323211`; hit dedup uses `tgt.ID` instead of `(tgt.ID, tgt.Generation)`; missing water-wall clipping (`WaterWallRects`); `CheckAbsorbed` inside 72px loop instead of before loop; missing `!t.borrowed` guard |
| `cast(slot, start, dest, target_id, now)` | `Cast` | `diff` | Missing `!t.borrowed` isolation for `_inspire`, `syncESlot`, and `emitCD` |
| `TankActions.remove_buff` (`323301`) | `RemoveBuff` (and `actor.go:1704`) | `match` | Removes dependent `323302` and `323303` |
| — | `HandlesSlot0Cast` | `extra-in-go` | Prevents generic slot-0 fallback on rejected basic attack (`start == dest`, out-of-bounds, CD) |
| — | `IsReady` | `extra-in-go` | Exposes `t.ready != nil` to `TankActor.IsChannelingOrReady()` |
| — | `SetBorrowedMode` | `missing-in-go` | Required for Kakashi borrowed E (`borrowed_e_rules.go:41`) |
| — | `ReduceENextCharge` | `missing-in-go` | Required for Guild skill `3300` (`guild_combat.go:630`) |
| — | `ShiftDeadlines` | `missing-in-go` | Replaces `OnSpawn` `RegisterDeadline` so `ShiftAll` works even without `OnSpawn` (e.g. borrowed donor) |

---

## Go-vs-Python Findings

### High

1. **Returning boomerang `323211` missing `Kind: "bullet"` (`captain.go:248-264`)**
   - `ret := &arena.FlightProjectile{...}` omitted `Kind: "bullet"`. `Arena.CheckAbsorbed` (`actor.go:3311`) and `AquamanBehavior.AbsorbProjectile` (`aquaman.go:153`) check `proj.Kind != "bullet"`, so Aquaman's Q dash shield could never intercept Captain's returning shield `323211`.
   - `ret` also omitted `AttackerAP: proj.AttackerAP` and hardcoded `ThroughWalls: true` instead of preserving `proj.ThroughWalls` (`false`), diverging from Python `ret = dict(flight, ...)` for `Aquaman`/`Zoro` `AbsorbProjectile` wall checks (Captain's own `HandleFlight` ignores static walls regardless).

2. **Boomerang hit deduplication ignores `tgt.Generation` (`captain.go:209, 220`)**
   - Python tracks `(target.id, target.generation)` in `flight['hits']`. Go used `proj.HasHit(tgt.ID)` / `proj.RecordHit(tgt.ID)`, which skips hitting a target that died and respawned while the boomerang was still in flight. Must use `proj.HitsGen` with `arena.ActorGenKey{ID: tgt.ID, Generation: tgt.Generation}`.

3. **Boomerang `HandleFlight` ignores temporary water walls (`captain.go:178-298`)**
   - In Python (`battle_runtime.py:449-481, 577-595`), `_water_blocked_flight` stops all non-Mikasa bullets on temporary water walls (such as ThuyTinh Q/R): it steps the flight only up to `wall_due` (so outbound does not reach `finish` and does not spawn `323211`) and expires the bullet (`ExpiredBullets`). Go `HandleFlight` ignored `a.WaterWallRects(nowMS)`.

4. **Missing `BorrowableBehavior.SetBorrowedMode` isolation (`captain.go`, `borrowed_e_rules.go:41`)**
   - `borrowed_e_rules.go:41` disables `_inspire` and enables `HasScaledERefund: true, ERefundScale: 1.25` for Captain (`10000031`).
   - Because `CaptainBehavior` did not implement `SetBorrowedMode(bool)`, Kakashi casting borrowed Captain E wrongly triggers `_inspire` (`323121`/`323122`) on allies, overwrites Kakashi's slot 1 `Cooldowns.Charges` via `syncESlot`, and emits Captain's `S1572` (`323201`) via `emitCD`.

### Medium

5. **Missing `ENextChargeReducer.ReduceENextCharge` for Guild skill `3300` (`captain.go`, `guild_combat.go:630`)**
   - Python (`guild_combat.py:289-291`) reduces `actor.e_next_charge` by 10000ms. Go `guild_combat.go:630` calls `ENextChargeReducer.ReduceENextCharge`, which `CaptainBehavior` did not implement, leaving `t.eNextCharge` unreduced.

6. **`allies` filter uses `!ac.IsNPC` instead of excluding `map_object`/`cow_object`/`totem` (`captain.go:136`)**
   - Python (`captain_actions.py:40-42`) excludes `map_object`, `cow_object`, and `totem` only—it buffs allied Robo NPCs, PvE allied NPCs, and allied summons. Go used `!ac.IsNPC`, wrongly excluding allied Robo/PvE NPCs.

7. **Command Aura (`323102`–`323104`) and Inspire (`323121`–`323122`) missing `Refresh: true` (`captain.go:128, 325`)**
   - Python passes `refresh=True` so existing buff IDs are reused and only `S1581` (to human target) is emitted instead of `S1559` + new `InstID` + `S1558` every 1000ms or every cast.

8. **`a.CheckAbsorbed` placed inside 72px enemy-contact loop (`captain.go:215`)**
   - In Python (`battle_runtime.py:574`), `_aquaman_absorbs` runs before `CaptainActions._flight` checks 72px target contacts. Calling `CheckAbsorbed` only inside the 72px target loop prevented Aquaman (96px radius) from absorbing the shield at 73–96px when no enemy was within 72px.

### Low

9. **Deadline registration via `OnSpawn` instead of `DeadlineShifter` (`captain.go:113`)**
   - Implementing `ShiftDeadlines(deltaMS int64)` (and removing `a.RegisterDeadline(&t.eNextCharge)` to avoid double-shifting) ensures `t.eNextCharge` shifts properly even if `OnSpawn` was not called.

---

## Fixes Applied

1. Implemented `SetBorrowedMode(borrowed bool)`, `ReduceENextCharge(...)`, and `ShiftDeadlines(deltaMS int64)` on `CaptainBehavior` (`captain.go`), removing `a.RegisterDeadline(&t.eNextCharge)` from `OnSpawn` to prevent double-shifting on `ShiftAll`.
2. Guarded `OnSpawn`, `_inspire`, `syncESlot`, `emitCD`, and `HandleFlight` cooldown emission when `t.borrowed` is `true` (`captain.go`).
3. Updated `allies(...)` to exclude `ac.IsMapObject` and `Stats["totem"] == "1"` / `Stats["cow_object"] == "1"` instead of `ac.IsNPC` (`captain.go`).
4. Added `applyBuffIDsRefresh` with `Refresh: true` for `323102`/`323103`/`323104` in `stepCommandAura` and `323121`/`323122` in `Cast` (`captain.go`).
5. Updated `HandleFlight` (`captain.go`):
   - Added temporary water-wall clipping/expiration via `a.WaterWallRects(nowMS)` matching `battle_runtime.py:_water_blocked_flight`.
   - Moved `a.CheckAbsorbed` before the target loop.
   - Switched boomerang hit deduplication from `proj.HasHit(tgt.ID)` to `(tgt.ID, tgt.Generation)` via `proj.HitsGen`.
   - Populated `Kind: "bullet"`, `AttackerAP: proj.AttackerAP`, and `ThroughWalls: proj.ThroughWalls` on spawned returning shield `323211`.
6. Added regression tests in `server-go/internal/domain/tanks/captain_parity_test.go`:
   - `TestCaptainSlot0RejectEBoomerangCDRAndShiftAll`
   - `TestCaptainSpaceCourageAndR`
   - `TestCaptainAuraInspireRefreshAndAllyFiltering`
   - `TestCaptainBoomerangGenDedupWaterWallAndAquamanReturnAbsorb`
   - `TestCaptainSpaceInterruptDecayDeathRespawnGuildAndBorrowed`

---

## Shared-File Issues (Deferred to Phase 3)

1. **`server-go/internal/domain/tanks/kakashi.go` (`HandleFlight` / `beginDonorRun` / `endDonorRun`)**:
   - In Python (`borrowed_e.py:250-251, 288-297`), when Kakashi borrows Captain's E (`10000031`), `HandleFlight` runs with `refunding=True`, aliases `e_next_charge` to Kakashi's slot 1 cooldown, and scales any cooldown reduction by `ERefundScale = 1.25`. In Go `kakashi.go:719`, `HandleFlight` calls `beginDonorRun(..., refunding=false, ...)` and does not alias `eNextCharge` to Kakashi's slot 1 CD.
2. **`server-go/internal/domain/modes/mode_actors.go` (`CowObjectBehavior` setup)**:
   - Unlike `Totem` (`stats["totem"] = "1"` at `mode_actors.go:1881`), `CowObject` and `Barn` (`mode_actors.go:1810-1858`) do not set `stats["cow_object"] = "1"` (or a `TankActor.IsCowObject` flag), so package `tanks` cannot distinguish `CowObject` from other `IsNPC` actors without checking `Stats["cow_object"]`.
3. **`server-go/internal/domain/arena/actor.go` (`ProjectileBlocked` vs `Zoro.AbsorbProjectile`)**:
   - In Python (`captain_actions.py:178` + `tank_actions.py:296`), Captain's 72px boomerang triggers Zoro `351401` reflect at 72px contact; in Go, `Zoro.AbsorbProjectile` checks 36px `TankContactRadius` and `ProjectileBlocked` does not check `351401`.

---

## Known Python Bugs (ADR-0005)

1. **Double `S1572` cooldown packet on return-hit charge completion (`captain_actions.py:183-186`)**:
   When a returning shield hit reduces `e_next_charge` to `<= now`, `self.update(now)` appends `self._cooldown(1)` and line 186 immediately appends `self._cooldown(1)` a second time.
2. **Return hit reduces `e_next_charge` even on 0-damage / stasis / immune hits (`captain_actions.py:181-186`)**:
   Python ignores the `dealt` boolean from `self.damage(...)` and reduces `e_next_charge` whenever a non-blocked enemy contact occurs.
3. **E boomerang ignores `is_untargetable()` (`captain_actions.py:168-177`)**:
   `CaptainActions._flight` does not call `self.projectile_targetable(flight, target, now)`, allowing the boomerang to hit stealthed (`358902`) enemies.
4. **R (`slot == 10`) target validation does not exclude `map_object`/`cow_object`/`totem` (`captain_actions.py:248-254`)**:
   Only checks `alive`, `camp == self.camp`, and distance `<= 600`.

---

## Skill Description vs Python Discrepancies

1. **E (`323201`) cooldown refund on return hit**:
   - XML `szDesc` says each damaged target on return reduces skill cooldown by `15%` (`15% * 8000 = 1200ms`).
   - Python (`captain_actions.py:1, 184`) explicitly uses a user-approved flat `-1200ms` reduction on `e_next_charge` regardless of CDR, and triggers on any non-blocked contact even if damage is 0.
2. **R (`323401`) buff duration**:
   - XML `BuffTemplate_table.xml` (`323401`, `323402`) specifies `iPersistTime=2000` (2.0s), whereas XML `SkillTemplate` `szDesc` says `1.25秒` (`1250ms`).
   - Python (`captain_actions.py:1, 285`) explicitly overrides `duration=1250` to match `szDesc`.
3. **Passive (`323101`) vs R Passive (`323401`) Command Aura values**:
   - XML `SkillTemplate` `323101` states `5%` movement speed / physical armor / energy armor, while `323401` passive states `10%`.
   - Python (`captain_actions.py:32, 81`) always applies `323102`/`323103`/`323104` (`+10%` in `BuffTemplate_table.xml`) from spawn regardless of R.
4. **E (`323201`/`323211`) wall piercing and return duration**:
   - XML does not mark `323201`/`323211` as wall-piercing, and XML `323211` has fixed `iLifeTime=600` / `iFlyRange=480`.
   - Python (`captain_actions.py:153, 165, 193-195`) ignores static walls (`wall = None`) on both outbound and return (while `battle_runtime._water_blocked_flight` still blocks on temporary water walls) and computes homing return `speed = round(800 * (1 + attr_bonus(37)))` and `duration = max(1, ceil(dist * 1000 / speed))`.
