# Tank Logic Parity Report: `tsubasa` (10000111)

- **Python oracle**: `server/domain/actions/tsubasa_actions.py` (`TsubasaActions`)
- **Go implementation**: `server-go/internal/domain/tanks/tsubasa.go` (`TsubasaBehavior`)
- **Go tests**: `server-go/internal/domain/tanks/tsubasa_parity_test.go`
- **Cross-file references inspected**:
  - `server/domain/battle/tank_actions.py` (`projectile_blocked`, `add_shield`, `damage`, `shoot`, `sync_speed`, `commit_hp`, `handle`)
  - `server/domain/battle/battle_runtime.py` (`_water_blocked_flight`, `_aquaman_absorbs`, `tick`)
  - `server/domain/battle/melee_common.py` (`prepare_displacement`, `aimed`, `enemies`, `piercing_step`)
  - `server/domain/battle/kakashi_borrowing.py` & `server/domain/battle/borrowed_e.py`
  - `server/domain/bots/bot_ai08.py`, `bot_ai19.py`, `bot_elite.py`
  - `server-go/internal/domain/arena/actor.go`, `arena.go`, `deadline.go`, `crystal_combat.go`
  - `server-go/internal/domain/tanks/factory.go`, `kit_helpers.go`, `kakashi.go`, `borrowed_e_rules.go`
  - `server-go/internal/domain/bots/controller.go`

---

## Function Parity Table

| Python (`tsubasa_actions.py`) | Go (`tsubasa.go`) | Status | Notes |
|---|---|---|---|
| `SLOTS` | `tsubasaSlots` | `match` | `{0: 386100, 1: 386201, 2: 386301, 10: 386401}` |
| `__init__` | `newTsubasaBehavior` | `match` | `eCount=2` |
| `_resource` | `AddResource` / `addMP` | `match` | Clamps `[0, 150]`, suppresses in Noel box (`NoelBoxID != 0`) |
| `_cooldown` | `emitCD` / `CooldownPacket` | `match` | Encodes `eCount` and `eNextCharge` for slot 1; `-1`/`0` otherwise |
| `on_spawn` | `OnSpawn` | `match` | Resets `ready`, `dash`, `reflections`, `reflectUsed`, `MP=150` (emits MP scene), applies `386101` |
| `blocked` | `Blocked` | `match` | `t.ready != nil || t.dash != nil` |
| `_speed` | `Speed` | `match` | Returns `0` while `ready` or `dash` active |
| `interrupt` | `Interrupt` | `diff` | `emitMoveScene` emits `Direction: 0` instead of `8` |
| `on_control` | `OnControl` | `match` | Interrupts on effect 30 or masked 35/66 (`&4` for `ready`, `&2` for `dash`) |
| `update` | `Update` | `diff` | Emits `386201` slot CD even when `t.borrowed == true` |
| `reflect_projectile` + `_event('tsubasa_reflect')` | `AbsorbProjectile` | `diff` | Missing `S1590` (`MsgID: 1590`) for humans, missing bot auto-reflect reply, missing wall/water/untargetable guards, double-shifts `req.end` via `RegisterDeadline` |
| `_reflect_reply` | `HandleInput(510)` | `diff` | Missing `reflectReply` helper for bots; swallows `C510` even when `t.borrowed && len(reflections)==0` |
| `handle(514)` | `HandleInput(514)` | `diff` | Does not capture `botAim` for bot reflect reply |
| `_push` | `pushTarget` | `diff` | Calls mutating `StopPosition` before `pos != cur`, passes `dir=0` to `SetMotion` (duplicate `MoveEvent`), uses `emitMoveScene` (`Direction: 0`) |
| `_hit` | `hitTarget` | `diff` | `DamageOptions` omits `SkillID`, `BulletID`, `AttackerAP`, `SourceGeneration`, `HasSourceGen`; `attack_key` cannot share crit key across `386110` bounces due to `actor.go` |
| `_flight` (`386411`) | `HandleFlight` (`386411`) | `diff` | Missing `WaterWallRects` check before `caught` |
| `_flight` (`386110`) | `HandleFlight` (`386110`) | `diff` | Missing `ProjectileBlockedInArena` and `WaterWallRects` checks |
| `_flight` (others) | `HandleFlight` (piercingStep) | `match*` | Shared `factory.go:piercingStep` has `waterPad=0` for `386301` (shared issue) |
| `cast` (`0`, `10`, `2`, `1`) | `Cast` | `diff` | Slot `1` registers `cast.previous`/`cast.finish` in `a.Deadlines` causing double-shift on `ShiftAll`, passes `dir=0` to `SetMotion`, uses `emitMoveScene` (`Direction: 0`) |
| `_event('tsubasa_dash')` | `stepDash` | `diff` | Excludes only `ac.IsNPC` (not `ac.NPCTemplateID != 0`), passes `dir=0` to `SetMotion`, uses `emitMoveScene` (`Direction: 0`) |
| `ShiftDeadlines` | `ShiftDeadlines` | `diff` | Double-shifts `t.dash.previous`, `t.dash.finish`, and `r.end` because they were also passed to `a.RegisterDeadline` |

---

## Go-vs-Python Findings

### High
1. **Missing `S1590` reflection prompt for humans and auto-reflect reply for bots (`tsubasa.go:226-258`)**:
   - Python `tsubasa_actions.py:364-368` emits `private(self, (1590, b''))` when a human Tsubasa absorbs an unreflected projectile, and immediately fires `_reflect_reply(dest, now)` for bots using `bot_brains['aim']` (fallback `position_at(now)`).
   - Go never emitted `MsgID: 1590` and never triggered bot reflection (`botAim`/`hasBotAim` were dead fields).
2. **Missing `ProjectileBlockedInArena` and `WaterWallRects` in `386110` / `386411` (`tsubasa.go:401-492`)**:
   - Python `tsubasa_actions.py:330` calls `self.projectile_blocked(other, now)` before hitting `386110` targets, and `battle_runtime.py:473` checks water walls before both `386110` and `386411`.
   - Go `386110` omitted `ProjectileBlockedInArena` (allowing bounces to bypass Daredevil dodge, `332206`, `323401`, `382121`, `334212`, `341401`, `318402`) and both `386110` and `386411` omitted `WaterWallRects`.
3. **Double-shifted deadlines on `ShiftAll(deltaMS)` (`tsubasa.go:73-86, 242, 602`)**:
   - `req.end`, `cast.previous`, and `cast.finish` were both registered via `a.RegisterDeadline(...)` and shifted again in `TsubasaBehavior.ShiftDeadlines`, causing pause/resume (`ShiftAll`) to shift dash and reflection timers twice.
4. **Borrowed Tsubasa swallows Kakashi's `C510` basic attacks (`tsubasa.go:261-283`)**:
   - When `t.borrowed == true` and `len(t.reflections) == 0`, `HandleInput(MsgCBattleAttack)` still returned `true`, causing `kakashi.go:352` to drop Kakashi's basic attacks (Python `kakashi_borrowing.py:315` only consumes `C510` when `view.reflections` is non-empty).

### Medium
5. **Duplicate and wrong-direction `MoveEvent` emissions (`tsubasa.go:187, 312, 315, 598, 608, 654, 657`)**:
   - Passing `dir = 0` to `SetMotion` (`actor.go:645`) emitted an extra `MoveEvent` with `Start` coordinates and `Direction: 0`, and `emitMoveScene` emitted `Direction: 0` instead of `8`.
6. **Missing wall/water/untargetable checks in `AbsorbProjectile` (`tsubasa.go:226-233`)**:
   - Because `actor.go`/`factory.go` invoke `CheckAbsorbed` before static/water wall checks, `AbsorbProjectile` could absorb projectiles through walls or while untargetable (`386311`).
7. **Incomplete `DamageOptions` in `hitTarget` (`tsubasa.go:325-329`)**:
   - Omitted `SkillID`, `BulletID`, `AttackerAP`, `SourceGeneration`, and `HasSourceGen`.
8. **`Update` emits `386201` cooldown packet when `t.borrowed == true` (`tsubasa.go:215`)**:
   - Python `borrowed_e.py:137-139` prevents donor `_cooldown` from overwriting the host's slot 1 skill ID.

### Low
9. **`pushTarget` mutates via `StopPosition` before `pos != cur` check (`tsubasa.go:301`)**:
   - Replaced with pure query `PeekStopPosition`.
10. **`stepDash` NPC exclusion (`tsubasa.go:632`)**:
    - Added `ac.NPCTemplateID != 0` alongside `ac.IsNPC` to match `not t.info.get('npc_template')`.
11. **Nil-safety on `req.power` / `proj.Power` (`tsubasa.go:274, 427`)**:
    - Guard against nil `*apd.Decimal` when computing reflect damage or `386413` shield amount.

---

## Fixes Applied

- Updated `server-go/internal/domain/tanks/tsubasa.go`:
  - Removed `a.RegisterDeadline(&req.end)` and `a.RegisterDeadline(&cast.previous, &cast.finish)` so `ShiftDeadlines` shifts them exactly once (while keeping `a.RegisterDeadline(&t.eNextCharge)` which `ShiftDeadlines` intentionally skips).
  - Emitted `arena.Packet{MsgID: 1590, ViewerID: cur.ID}` for human players in the `AbsorbProjectile` queued callback, and immediately invoked `reflectReply` for bots using `t.botAim` (fallback `cur.PositionAt(dueMS)`).
  - Updated `HandleInput(MsgCBattleAim)` to capture `t.botAim` / `t.hasBotAim` for non-human actors while returning `false` when `t.dash == nil`.
  - Updated `HandleInput(MsgCBattleAttack)` to return `false` when `t.borrowed && len(t.reflections) == 0` so Kakashi can basic attack normally, while preserving Python's `C510` swallow for native Tsubasa.
  - Added `IsUntargetable`, static wall (`!proj.ThroughWalls`), and water wall checks to `AbsorbProjectile`.
  - Added `WaterWallRects` checks to `386411` and `386110` in `HandleFlight`, and added `self.ProjectileBlockedInArena(a, best, proj.Basic, nowMS)` to `386110`.
  - Passed `dir = 8` to `SetMotion` and emitted `arena.MoveEvent` with `Direction: 8` directly in `Interrupt`, `pushTarget`, `Cast(1)`, and `stepDash`.
  - Populated `SkillID`, `BulletID`, `AttackerAP`, `SourceGeneration`, `HasSourceGen` in `hitTarget`'s `DamageOptions`.
  - Guarded `t.emitCD(a, self, 1)` in `Update` with `if !t.borrowed`.
  - Used `target.PeekStopPosition` in `pushTarget` and `ac.IsNPC || ac.NPCTemplateID != 0` in `stepDash`.
- Added comprehensive parity regression tests in `server-go/internal/domain/tanks/tsubasa_parity_test.go`.

---

## Shared-File Issues (Deferred to Phase 3)

1. `server-go/internal/domain/tanks/factory.go:423` (`piercingStep`): uses `waterPad = 0` for all templates instead of `96` for `386301` (`server/domain/battle/battle_runtime.py:473`), and invokes `a.CheckAbsorbed` (`factory.go:405`) before static wall, water wall, and target distance sorting.
2. `server-go/internal/domain/arena/actor.go:3131, 3169, 3310` (`FlightStep` / `CheckAbsorbed`): skips `_aquaman_absorbs` and `_water_blocked_flight` when `Behavior.HandleFlight` returns `true`, and checks `CheckAbsorbed` before static/water walls and nearest-contact sorting.
3. `server-go/internal/domain/arena/actor.go:2554, 3512` (`Damage` / `executeCast`): `DamageContextID` is not persisted per `FlightProjectile` (`attack_key`) across `FlightStep` ticks, so Tsubasa's `386100` -> `386110` basic bounces cannot share a single `CrystalCritKey` (`tsubasa_actions.py:211`).
4. `server-go/internal/domain/tanks/kit_helpers.go:52` (`emitMoveScene`): constructs `arena.MoveEvent` with `Direction: 0` instead of `8` (`server/domain/battle/combat_protocol.py:33`).
5. `server-go/internal/domain/bots/controller.go:1082-1090`: when retreating with `10000111` while `dash == nil`, `steerDest` uses `brain.Goal` instead of `dest`, and `Brain` lacks an `Aim` sync outside `MsgCBattleAim`.

---

## Known Python Bugs (ADR-0005)

1. `server/domain/actions/tsubasa_actions.py:137-144`: `handle()` unconditionally intercepts `message == 510` (`MsgCBattleAttack`) for `_reflect_reply` and never falls through to `super().handle(510, payload)` (like `zoro_actions.py:205`), so unsolicited `C510` cannot trigger basic attacks (`slot=0`). Ported faithfully to Go (`!t.borrowed` returns `true` on `MsgCBattleAttack`).
2. `server/domain/actions/tsubasa_actions.py:249, 278, 343`: `386411` and `386110` emit `expired_bullets` on wall/expiry, and `386111` reflection queues `tsubasa_reflect` with `end = now + 2000` independent of `386111`'s remaining time. Ported faithfully.

---

## Skill Description vs Python Discrepancies

1. **`386101` vs `386401` / Python bounce damage reduction & count**:
   - `SkillTemplate_table.xml` `[386101]` states basic bounces reduce damage by **25%** per bounce and mentions an automatic reflect every 3s ("每3秒自动反弹一个飞行道具按鼠标方向，释放技能后...").
   - `SkillTemplate_table.xml` `[386401]` / `[386411]` and Python `tsubasa_actions.py:185, 205` instead reduce bounce damage by **50%** per bounce (`* D('.5')`), cap at **3** bounces, and grant `386111` only on E (`386201`) and catching R's return (`386411`), not every 3s or on every skill.
2. **`386110` damage school**:
   - `SkillTemplate_table.xml` `[386110]` lists `伤害类型：能量` (energy), whereas Python `tsubasa_actions.py:206` deals `school='physical'` damage.
3. **`386411` reflect window & damage**:
   - `SkillTemplate_table.xml` `[386411]` `szDesc` says **2s** absorb window and **150%** physical damage ("2秒内...造成#PH_150%_IC#的物理伤害"), whereas `[386201]` `szDesc` says **1.5s** and **100% of attacker's attack** ("1.5秒内...造成(攻击者攻击X100%)的物理伤害"), and `BuffTemplate_table.xml` `[386111]` has `iPersistTime=1500` and Python `tsubasa_actions.py:105, 130` uses **1.5s** (`386111`) and **100% of attacker's `attacker_ap`**.
4. **`386231` bounce dash range**:
   - `SkillTemplate_table.xml` `[386231]` lists `iRange=480`, whereas Python `tsubasa_actions.py:413` dashes `300` units (`aimed(bounce, cast['dest'], 300, fixed=True)`).
5. **`386311` untargetable buff duration**:
   - `BuffTemplate_table.xml` `[386311]` has `iPersistTime=400`, whereas Python `tsubasa_actions.py:482` applies `386311` with explicit `duration=500`.
6. **`386403` speed buff decay & `386401` CD reduction**:
   - `SkillTemplate_table.xml` `[386401]` `szDesc` states self +100% move speed decays over 1.5s ("(效果随时间衰减)"), whereas `BuffTemplate_table.xml` `[386403]` has no `fTimeEffectValA` (constant +100% for 1.5s).
   - `[386401]` `szDesc` says catching reduces R cooldown by 25% ("降低该技能冷却25%"); Python `tsubasa_actions.py:281` reduces the **remaining** cooldown by 25% (`now + round(max(0, cooldown - now) * D('.75'))`).
