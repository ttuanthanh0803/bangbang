# Tank Parity Review: thachsanh (`10000063` / `ThachSanhActions`)

- **Python oracle**: `server/domain/actions/thachsanh_actions.py` (`ThachSanhActions`)
- **Go implementation**: `server-go/internal/domain/tanks/thachsanh.go` (`ThachSanhBehavior`)
- **Go parity test**: `server-go/internal/domain/tanks/thachsanh_parity_test.go`
- **Cross-file references inspected**:
  - `server/domain/battle/tank_actions.py` (`TankActions.damage`, `shoot`, `defense_buff` `338105`/`338306`, `damage_immune` `338103`, `attr_bonus`, `_speed`, `blocked`, `skill_sealed`, `cleanse`, `remove_buff`, `handle`)
  - `server/domain/battle/battle_runtime.py` (`SUPPORTED_TANKS`, `_water_blocked_flight`, `_aquaman_absorbs`, `tick`)
  - `server/domain/battle/melee_common.py` (`prepare_displacement`)
  - `server/domain/battle/borrowed_e_rules.py` (`63: ('_reward',)`)
  - `server/domain/bots/bot_ai01.py`, `bot_ai.py`, `bot_elite.py` (`10000063`)
  - `server-go/internal/domain/arena/actor.go` (`HandleInput`, `executeCast`, `CooldownPacket`, `Damage`, `ApplyBuff`, `removeBuff`, `FlightStep`, `CheckAbsorbed`, `DamageImmune`, `Blocked`, `AttrBonus`, `Speed`)
  - `server-go/internal/domain/tanks/borrowed_e_rules.go` (`10000063`), `kakashi.go` (`SetBorrowedMode`, `HandleFlight`, `castBorrowed`), `factory.go`, `kit_helpers.go`

---

## 1. Function Parity Table

| Python (`ThachSanhActions`) | Go (`ThachSanhBehavior`) | Status | Notes |
|---|---|---|---|
| `SLOTS` | `thachSanhSlots` | match | `{0: 338100, 1: 338201, 2: 338301, 10: 338101}` |
| `SPACE` | `thachSanhSpace` | match | `(338302, 338303, 338304, 338305, 338306)` |
| `__init__` | `NewThachSanhBehavior` | diff | Lacked `borrowed bool` / `SetBorrowedMode(bool)` for Kakashi borrowed-E `_reward` isolation (`borrowed_e_rules.py:226`). |
| `_cooldown` / `_basic_slot` | `CooldownPacket` / `emitCD` / `emitBasicSlot` | match | Switches slot 0 skill to `338311` while buff `338302` active; emits S1579 only when `self.ID == 1` plus S1572. |
| `on_spawn` | `OnSpawn` | diff | Applies `338411, 338412, 338413` and calls `emitBasicSlot`; should defensively clear `t.roll = nil` on respawn. |
| `remove_buff` | `RemoveBuff` | match | Emits `emitBasicSlot` when `338302` is removed (only called by `actor.removeBuff` when the buff existed). |
| `blocked` | `Blocked` | match | Blocks move/attack while `roll != nil` in addition to `BaseBehavior.Blocked`. |
| `interrupt` | `Interrupt` | match | Clears `roll`, snaps/clears motion, sets `ForcedUntil = nowMS`, emits move `(pos, 0, 5)`, removes `338106`. |
| `_reward` | `reward` | diff | Should be suppressed when `t.borrowed` is true (Kakashi borrowed E); otherwise matches `338421` stack, `SPACE` +5s duration extension (`338302..338306`), `338405`/`338406`, and R (`slot 10`) CD reset + S1572. |
| `_hit` | `hitTarget` | diff | 1) Missing `CriticalHandled: proj.Basic` and `DisableCrystalVamp: proj.Basic` (plus `SkillID: proj.SkillTemplate`), causing double crystal crit/vamp on basic attacks. 2) `isThachSanhRewardTarget` (added in `5746057b`) diverged from Python `if was_alive and not target.alive:`. |
| `_flight` (+ `battle_runtime` checks) | `HandleFlight` | diff | 1) Missing `WaterWallRects` flight truncation/expiry (`battle_runtime.py:449-480, 577-595`). 2) `CheckAbsorbed` only ran inside `contacts` loop instead of before wall/contact resolution (`battle_runtime.py:574-576`). 3) `WallContact` passed `bullets=false` and lacked `max64(1, ...)` guard. |
| `_event` (`thach_roll_end`) | `Cast` slot 10 timer closure | diff | Missing `cur.Alive && cur.Generation == roll.generation` guard (`thachRoll.generation` was unused). |
| `cast` | `Cast` (+ `HandlesSlot0Cast`) | diff | 1) `Cast` called `emitCD(a, self, slot, false, nowMS)` AND `executeCast` emitted `CooldownPacket`, producing duplicate `S1572` on every cast (and leaking `S1572` onto Kakashi). 2) Slot 10 passed `dir=0` to `SetMotion`, emitting an extra `MoveEvent(start, dir=0)` before `emitMoveScene(dest, dir=8)`. |

---

## 2. Go-vs-Python Findings

### High
1. **Missing `WaterWallRects` blocking and misplaced Aquaman `CheckAbsorbed` in `HandleFlight` (`thachsanh.go:164-207`)**:
   - In Python `battle_runtime.py:449-480, 574-595`, `_aquaman_absorbs` runs before `_water_blocked_flight` and `_flight` regardless of whether an enemy actor is within `36px` (`TankContactRadius`), and `_water_blocked_flight` truncates `stepMS` at any water-wall intersection (`max(prevMS, min(finishMS-1, prevMS + floor((nowMS-prevMS)*wh)))`) and expires the bullet (`ExpiredBullets`) — even for piercing Space arrows (`338311`).
   - Go only called `a.CheckAbsorbed` inside `for _, c := range contacts` (so Aquaman dashing in open space within `96px` never absorbed arrows) and never checked `a.WaterWallRects(nowMS)` at all (so ThachSanh arrows pierced ThuyTinh water walls).
2. **Missing `CriticalHandled: proj.Basic` and `DisableCrystalVamp: proj.Basic` in `hitTarget` (`thachsanh.go:143-148`)**:
   - Python (`thachsanh_actions.py:92-93`) passes `critical_handled=flight['basic']` and `crystal_vamp=not flight['basic']` because ThachSanh snapshots `attr_bonus((27,))`, `attr_bonus((31,))`, and `attr_bonus((28,))` (which already include crystal basic crit and crystal basic vamp) at projectile launch.
   - Without these flags in Go `DamageOptions`, `TankActor.Damage` (`actor.go:2559, 2760`) evaluates crystal critical chance a second time and adds crystal basic vamp a second time on basic attacks (`338100`/`338311`).
3. **Missing `BorrowableBehavior` (`SetBorrowedMode`) isolation for Kakashi borrowed E (`10000063`)**:
   - Both `borrowed_e_rules.py:226` and `borrowed_e_rules.go:54` disable `_reward` when Kakashi borrows ThachSanh's E (`338201`).
   - Because `ThachSanhBehavior` did not implement `SetBorrowedMode(bool)`, killing an enemy with borrowed `338201` triggered `t.reward` on Kakashi (granting `338421` crit stacks and resetting R if `338305` were present).
4. **`isThachSanhRewardTarget` diverges from Python oracle (`thachsanh.go:111-116, 149`)**:
   - Commit `5746057b` added `isThachSanhRewardTarget` in Go (excluding turrets, bases, map objects, summons) without changing Python `thachsanh_actions.py:97`, which triggers `self._reward(now, flight['source_generation'])` on any `was_alive and not target.alive`.
   - Per Rule 1 (Python is the absolute oracle, ADR-0005), Go must match `if wasAlive && !target.Alive && !t.borrowed`.

### Medium
5. **Duplicate `S1572` cooldown packet on every `Cast` (`thachsanh.go:251`)**:
   - `Cast` called `t.emitCD(a, self, slot, false, nowMS)` and `TankActor.executeCast` (`actor.go:3543`) immediately emits `t.Behavior.CooldownPacket(a, t, req.Slot, nowMS)`, emitting two identical `S1572` packets per cast (and emitting ThachSanh's slot 1 `S1572` directly onto Kakashi when borrowed).
6. **Duplicate `MoveEvent` in R (`slot == 10`) roll (`thachsanh.go:313, 316`)**:
   - `self.SetMotion(a, body, rollDest, 720, 0, 4, nowMS)` passed `dir = 0`, causing `setMotionClipped` (`actor.go:645`) to emit `MoveEvent{X: startPt, Direction: 0, Speed: 720, Kind: 4}` in addition to `emitMoveScene(a, self, intPoint(self.Motion.Dest), 720, 4)`. Python emits only one `MoveEvent` with `dest` and `direction = 8`.

### Low
7. **Unused `thachRoll.generation` & minor defensive guards (`thachsanh.go:17, 61, 95, 303, 324`)**:
   - `roll_end` timer closure should check `cur.Alive && cur.Generation == roll.generation` alongside `t.roll == roll`.
   - `OnSpawn` should reset `t.roll = nil`.
   - `reward` can use `self.BuffByTemplate(tmpl, nowMS)`.
   - `Cast` slot 10 cleanse loop should trim XML field strings (`strings.TrimSpace`) and pass `SkillID: proj.SkillTemplate` in `DamageOptions`.

---

## 3. Fixes Applied
Applied in `server-go/internal/domain/tanks/thachsanh.go` and `server-go/internal/domain/tanks/thachsanh_parity_test.go`:

- Added `borrowed bool` and `SetBorrowedMode(borrowed bool)` to `ThachSanhBehavior`; guarded `t.reward` with `!t.borrowed` so Kakashi borrowed-E kills never grant `338421` / `338405` / `338406` / R-reset.
- Removed `isThachSanhRewardTarget` and matched Python (`thachsanh_actions.py:97`) `if wasAlive && !target.Alive && !t.borrowed`.
- In `hitTarget`, passed `SkillID: proj.SkillTemplate`, `BulletID: proj.ID`, `CriticalHandled: proj.Basic`, and `DisableCrystalVamp: proj.Basic` in `arena.DamageOptions`.
- In `HandleFlight`, moved `a.CheckAbsorbed` to run at the start of each step (before wall/contact resolution), added `a.WaterWallRects(nowMS)` truncation (`stepMS` / `end`) and `ExpiredBullets` expiry (matching `battle_runtime.py:449-480, 574-595`), passed `bullets=true` to `a.Map.WallContact`, and guarded `max64(1, finishMS-beginMS)`.
- Guarded `t.emitCD(a, self, slot, false, nowMS)` in `Cast` against `t.borrowed` and active `ExecuteCast`/`HandleInput` dispatch so `executeCast` emits `CooldownPacket` (`S1572`) once.
- Passed `dir = 8` to `self.SetMotion(a, body, rollDest, 720, 8, 4, nowMS)` in slot 10 so only one `MoveEvent` (`dest`, `direction=8`, `kind=4`) is emitted.
- Checked `cur.Alive && cur.Generation == roll.generation` in `roll_end` closure, cleared `t.roll = nil` in `OnSpawn`, used `self.BuffByTemplate(tmpl, nowMS)` in `reward`, and trimmed XML strings in slot 10 cleanse.
- Updated `thachsanh_parity_test.go`: updated kill-reward test to `TestThachSanhRewardMatchesPythonOracleOnAnyKill` and added `TestThachSanhNoDuplicateCooldownOrRollMoveEvents`, `TestThachSanhCrystalCritAndVampNoDoubleDip`, `TestThachSanhECapSlowSpaceLifecycleRStunCleanseAndShiftAll`, and `TestThachSanhWaterWallAquamanAbsorbAndBorrowedE`.
- Verification: `gofmt -l internal/domain/tanks/thachsanh.go internal/domain/tanks/thachsanh_parity_test.go` clean; `go build -gcflags="-e" ./internal/domain/tanks` produced zero errors in `thachsanh.go`; `go test -v ./internal/domain/tanks -run '^TestThachSanh'` failed to compile `tanks` solely due to sibling `timegoddess.go:407:3` in the parallel batch.

---

## 4. Shared-File Issues (deferred to Phase 3)
None specific to ThachSanh's kit; all `actor.go` (`338103` `DamageImmune`, `338105`/`338306` `Damage` reductions & `DefenseBuff`, `HandleInput`, `executeCast`, `AttrBonus`, `Speed`), `borrowed_e_rules.go` (`10000063`), and `factory.go` (`emitCooldownSlot`) contracts match Python.

---

## 5. Known Python Bugs (ADR-0005)
1. **Kill reward (`_reward`) fires on any enemy entity kill (`thachsanh_actions.py:97`)**:
   - Python checks only `if was_alive and not target.alive:`, so killing turrets, bases, map objects, or summons also grants `338421` (+5% crit stack) and extends Space (`338302..338306`) + resets R (`slot 10`). (Commit `5746057b` had attempted to restrict this in Go only; Go is restored to match the Python oracle.)
2. **`_flight` does not check `target.is_untargetable()` (`thachsanh_actions.py:109-113`)**:
   - `_flight` filters only `target.alive and target.camp != self.camp and (target.id, target.generation) not in flight['hits']`, without `not target.is_untargetable()` (though `target.in_stasis()` still blocks `damage` and `_buff`). Preserved in Go.

---

## 6. Skill Description vs Python Discrepancies
1. **`338101` (R — 蓄势待发) hidden 0.5s damage immunity & full CC cleanse**:
   - XML `338101` `szDesc` does not mention the 0.5s all-damage immunity buff (`338103`, `nEffectType=21, iPersistTime=500`) applied on roll, and only states usability while stunned (`本技能眩晕状态下可释放`), whereas Python (`thachsanh_actions.py:223-234, 237`) applies `338103` and cleanses all negative (`iAspect=-1`) stun/silence/root/ban/slow buffs (`effect in (30, 35, 36, 66)` or `effect==201 & nTypeParam==11 & val<0`).
2. **`338301` (Space — 百步穿杨) hidden 25% MaxHP heal & `338311` static wall piercing**:
   - XML `338301` VI `szDesc` does not mention the instant `25% max_hp` heal (`thachsanh_actions.py:215`).
   - XML `338302` `szBuffDesc` only describes piercing targets (`穿透目标`), whereas Python (`thachsanh_actions.py:118-120`, commit `5746057b`) allows `338311` to pierce static inner walls too (`wall = None`).
3. **`338401` (Passive — 百步穿杨(被动)) vs `338301` vs `338405`/`338406` vs Python**:
   - XML `338401` `szDesc` says Space kills grant `+70%` crit chance (`额外获得70概率暴击`) without specifying duration extension; XML `338301` VI `szDesc` says `+25%` lifesteal and `+25%` crit damage for 5s; XML `BuffTemplate 338406` `szBuffDesc` says crit rate (`暴击率`) while its `nTypeParam=31` is crit damage (`+0.25`).
   - Python (`thachsanh_actions.py:61-69`) extends active `SPACE` buffs (`338302..338306`) by `+5000ms`, applies `338405` (+25% basic lifesteal) and `338406` (+25% crit damage) for 5s, and resets R (`slot 10`) cooldown to 0 (no +70% crit chance).
4. **`338201` (E — 箭无虚发) 225% cap applied to raw damage**:
   - XML `338201` `szDesc` states "对同一个敌人最多造成 225% 的物理伤害"; Python (`thachsanh_actions.py:78-79`) caps **raw** damage (`power * 2.25`) before armor and shield reductions.
