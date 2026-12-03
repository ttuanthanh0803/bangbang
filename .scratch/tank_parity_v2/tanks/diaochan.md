# Tank Parity Review: diaochan (`10000074`, `DiaoChanActions`)

- **Python Oracle**: `server/domain/actions/diaochan_actions.py`
- **Go Implementation**: `server-go/internal/domain/tanks/diaochan.go`
- **Go Parity Tests**: `server-go/internal/domain/tanks/diaochan_parity_test.go`
- **Cross-References Checked**:
  - `server/domain/battle/tank_actions.py`
  - `server/domain/battle/battle_runtime.py`
  - `server/domain/battle/melee_common.py` (`prepare_displacement`)
  - `server/domain/battle/borrowed_e.py` (`10000074` lifesteal block) & `server/domain/battle/borrowed_e_rules.py` (`10000074: {'_mark': nothing}`)
  - `server/domain/bots/bot_ai06.py` & `server-go/internal/domain/bots/profiles_ai01_20.go`
  - `server-go/internal/domain/arena/actor.go`, `arena.go`, `deadline.go`, `packets.go`
  - `data/xmlpack/{TankBaseTemplate,SkillTemplate,BuffTemplate,EffectTemplate}_table.xml`

---

## 1. Function Parity Table

| Python (`DiaoChanActions`) | Go (`DiaoChanBehavior`) | Status | Notes |
|---|---|---|---|
| `SLOTS`, `MARKS`, `__init__` | `diaoChanSlots`, `diaoChanMarks`, `newDiaoChanBehavior` | `match` | Added `borrowed bool` + `SetBorrowedMode` for Kakashi borrowed E |
| `_cooldown(slot)` | `CooldownPacket`, `emitCD`, `syncSpaceSlot`, `syncCooldownSlots` | `diff` | `syncCooldownSlots` ranged over Go map (`diaoChanSlots`) -> fixed to deterministic slice |
| `on_spawn(now)` | `OnSpawn` | `match` | Registers `&d.spaceNextCharge`, syncs slots, applies `348101`, `348102` |
| `_speed(now)` | `Speed` | `match` | Returns `0` while `ready` or `dash` active |
| `blocked(action, now)` | `Blocked` | `match` | Returns `true` while `ready` or `dash` active |
| `interrupt(now)` | `Interrupt` | `diff` | `emitMoveScene` emitted `Direction: 0` instead of `8` -> fixed to `diaoChanMoveScene` (`Direction: 8`) |
| `update(now)` | `Update` | `match` | Interrupts `ready` if sealed; refills `spaceCount` up to 3 on `spaceNextCharge` |
| `_mark(target, power, generation, now)` | `applyMark` | `diff` | Missing `d.borrowed` guard; removed absent mark templates unconditionally; hoisted `steal` outside AoE loop -> fixed all 3 |
| `_impact(flight, target, now)` | `impact` | `diff` | Missing `d.borrowed` lifesteal suppression (`borrowed_e.py:160`) -> fixed |
| `_charm(cast, now)` | `stepCharm` | `diff` | `SetMotion` passed `dir=0` + `emitMoveScene` (`Direction: 0`), emitting duplicate `MoveEvent`s with wrong direction -> fixed to `dir=8` + `diaoChanMoveScene` (`Direction: 8`) |
| `_flight(flight, now)` | `HandleFlight` | `diff` | (1) Returning fan `348311` registered deadlines in BOTH `a.Deadlines` and `a.RegisterProjectile` -> double-shifted on `ShiftAll`; (2) `CheckAbsorbed` was inside `contacts` loop; (3) `ret` omitted `AttackerAP`/metadata; (4) manual bubble sort -> fixed all 4 |
| `_event` (`diao_flowers`) | `queueFlowers` | `match` | `idx==0` radius `336` (aborts chain if empty), `idx>0` radius `480`, `TeamVisible`, tank-before-NPC priority |
| `_event` (`diao_dash_end`) | `Cast` (`diao_dash_end` closure) | `match` | Checks `d.dash != cast`, calls `PrepareDisplacement(false, false)`, clears dash/motion/forcedUntil, `SyncSpeed` |
| `_event` (`diao_cast`) | `Cast` (`diao_cast` closure) | `diff` | `SetMotion` passed `dir=0` + `emitMoveScene` (`Direction: 0`), emitting duplicate `MoveEvent`s with wrong direction -> fixed to `dir=8` + `diaoChanMoveScene` (`Direction: 8`) |
| `cast(slot, start, dest, target_id, now)` | `Cast` | `diff` | Slot 1 rounded `360`-dist aim point via `aimedPoint` before `MoveDestination` instead of passing unrounded `geometry.PointAt` -> fixed |
| *(Kakashi donor)* | `SetBorrowedMode` | `missing-in-go` | Implemented `arena.BorrowableBehavior` (`SetBorrowedMode(bool)`) |

---

## 2. Go-vs-Python Findings (by Severity)

### Critical
1. **Returning fan `348311` double-shifts deadlines on `ShiftAll(deltaMS)` (`diaochan.go:395-396`)**:
   - `HandleFlight` called both `a.RegisterDeadline(&ret.Begin, &ret.Previous, &ret.Finish)` and `a.RegisterProjectile(ret)`.
   - `Arena.ShiftAll` shifts both `a.Deadlines` and `a.activeProjectiles`, shifting `ret.Begin`, `ret.Previous`, and `ret.Finish` by `2 * deltaMS`. On pause/resume during a returning fan, `nowMS - prevMS` became `-deltaMS`, driving the projectile backwards.

### High
2. **Duplicate & malformed `MoveEvent` packets in `stepCharm`, `diao_cast`, and `Interrupt` (`diaochan.go:149, 258, 261, 476, 495`)**:
   - `TankActor.SetMotion` emits a `MoveEvent` at `startPt` whenever `dir != 8`. Passing `dir = 0` in `stepCharm` and `diao_cast` caused an extra `MoveEvent` before `emitMoveScene`, and `emitMoveScene` itself emits `Direction: 0` instead of `8` (`combat_protocol.move_event`).
3. **`a.CheckAbsorbed` inside `for _, c := range contacts` (`diaochan.go:346`)**:
   - Absorbers (e.g., Aquaman Q at 96px, Tsubasa Space, Zoro Space) that intercept a projectile without being in `contacts` were skipped whenever `contacts` was empty. `CheckAbsorbed` must run before `contacts` after computing `start`/`end`.
4. **Missing `BorrowableBehavior` (`SetBorrowedMode`) for Kakashi borrowed E (`10000074`)**:
   - Python (`borrowed_e_rules.py` & `borrowed_e.py:160`) disables `_mark` and suppresses lifesteal when Kakashi casts borrowed DiaoChan E. Without `SetBorrowedMode`, Go applied `348111` marks and 25% lifesteal on `348211` hits.

### Medium
5. **`applyMark` unconditionally calls `RemoveBuffByTemplate` for absent marks (`diaochan.go:180`)**:
   - Python checks `if target.has_buff(t, now)` before removing each mark, avoiding spurious `BuffVersions` bumps and `SyncSpeed` calls.
6. **`applyMark` hoists `steal` outside the AoE loop (`diaochan.go:187-200`)**:
   - Python evaluates `self.alive and generation == self.generation` per victim inside the loop (relevant if an earlier target's reflect kills DiaoChan).
7. **Returning fan `348311` omits `AttackerAP` and inherited flight fields (`diaochan.go:375-391`)**:
   - Python `dict(flight, ...)` preserves `attacker_ap`, `lifesteal`, `reflected`, `proc`, `basic`, `inverse_armor`, `critical_display`.

### Low
8. **Slot 1 `MoveDestination` pre-rounds aim point (`diaochan.go:454`)**:
   - Python passes unrounded `point_at(start, dest, 360 / math.dist(start, dest))` into `move_destination`.
9. **Nondeterministic map iteration in `syncCooldownSlots` (`diaochan.go:81`) & manual bubble sort (`diaochan.go:338-344`)**:
   - Replaced with ordered slot slice `[]int{0, 1, 2, 10}` and `sort.SliceStable`.

---

## 3. Fixes Applied
- Added `borrowed bool` and `SetBorrowedMode(borrowed bool)` to `DiaoChanBehavior`; skipped `applyMark` and `steal` in `impact` when `d.borrowed` is true.
- Removed duplicate `a.RegisterDeadline(&ret.Begin, &ret.Previous, &ret.Finish)` in `HandleFlight` so `348311` shifts once via `a.RegisterProjectile(ret)`.
- Moved `a.CheckAbsorbed` before `contacts` in `HandleFlight` and copied `AttackerAP` / flight metadata onto `ret`.
- Passed `dir = 8` to `SetMotion` in `stepCharm` and `diao_cast`, and emitted single `MoveEvent`s with `Direction: 8` via `diaoChanMoveScene` in `Interrupt`, `stepCharm`, and `diao_cast`.
- Guarded mark removals in `applyMark` with `target.HasBuff(tmpl, nowMS)` and evaluated `steal` inside the AoE victim loop.
- Passed unrounded `geometry.PointAt` into `self.MoveDestination` for slot 1; replaced `range diaoChanSlots` with ordered slice and bubble sort with `sort.SliceStable`.

---

## 4. Shared-File Issues (Deferred to Phase 3 — Not Edited)
1. `server-go/internal/domain/tanks/kakashi.go` & `borrowed_e_rules.go`: `borrowedDonorRule.BlockLifesteal` (`borrowed_e_rules.go:30,42,59`) is defined for `10000033` and `10000074` but never enforced in `kakashi.go`. (DiaoChan's side is mitigated via `d.borrowed` in `diaochan.go`, while shared enforcement remains missing in `kakashi.go`.)
2. `server-go/internal/domain/tanks/kit_helpers.go:52`: `emitMoveScene` leaves `MoveEvent.Direction` as `0` instead of `8` (Python `combat_protocol.move_event`).

---

## 5. Known Python Bugs (ADR-0005 — Ported Faithfully)
1. `diaochan_actions.py:74-79` (`_mark`): 5-stack AoE detonation checks `victim.alive and victim.camp != self.camp and math.dist(...) <= 192` without checking `victim.is_area_targetable()`, and does not guard on `arena.pk['finished']` before applying mark buffs.
2. `diaochan_actions.py:128-158` (`_charm`): Uses base `int(target.stats['iSpeed']) * 0.5` rather than dynamic speed, and continues stepping if DiaoChan dies during the 1s charm.
3. `diaochan_actions.py:224-231` (`_flight`): `sorted(contacts)` loop does not re-check `target.alive` between multi-target hits on the same tick (individual `damage`/`_mark`/`_buff` calls still guard `target.alive`).

---

## 6. Skill Description vs Python Discrepancies
1. **Passive `348101` root duration & periodic flowers**:
   - `SkillTemplate 348101` `szDesc` says "定身1秒" (1s root) and `szDesc2` describes periodic auto-firing flowers (max 3), whereas `SkillTemplate 348401` `szDesc`, `BuffTemplate 348123` (`iPersistTime=500`), and Python `diaochan_actions.py` use a **0.5s** root and have **no** periodic passive flowers.
2. **E `348201` invincibility duration**:
   - `SkillTemplate 348201` `szDesc` says **1s** invincibility, while `BuffTemplate 348202` has `iPersistTime=500` (0.5s). Python explicitly overrides `duration=1000` (1s), matching `szDesc`.
3. **Space `348301`/`348311` building damage & CD reduction**:
   - `SkillTemplate 348301` `szDesc` and `EffectTemplate 348301/348311` (`nBuildingAmend=50`) specify 50% reduced damage vs buildings; Python deals 100% damage (`nBuildingAmend` is not applied).
   - `EffectTemplate 348303/348313` specifies 20% CD reduction of E (`348201`) only, while `SkillTemplate 348301` `szDesc` and Python reduce **both E and R** remaining CD by **30%**.
