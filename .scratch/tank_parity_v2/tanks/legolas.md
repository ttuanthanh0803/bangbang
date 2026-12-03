# Tank Parity Review: `legolas` (`10000041` / `LegolasActions`)

- **Python oracle:** `server/domain/actions/legolas_actions.py`
- **Go implementation:** `server-go/internal/domain/tanks/legolas.go`
- **Go tests:** `server-go/internal/domain/tanks/legolas_parity_test.go`
- **XML references:** `TankBaseTemplate_table.xml` (`10000041`), `SkillTemplate_table.xml` (`315100`, `315201`, `315301`, `315401`), `BuffTemplate_table.xml` (`315101`-`315103`, `315112`, `315121`, `315203`, `315305`, `315405`, `315411`), `EffectTemplate_table.xml`, `SceneItem_Templet.xml`.

---

## 1. Function Parity Table

| Python (`LegolasActions`) | Go (`LegolasBehavior`) | Status | Notes |
|---|---|---|---|
| `__init__` | `NewLegolasBehavior`, `OnSpawn`, `syncCooldownSlots`, `syncECharge` | `diff` | Go `syncCooldownSlots` iterates map `legolasSlots`; missing `SetBorrowedMode` guard for Kakashi borrowed E |
| `_cooldown(slot)` | `CooldownPacket`, `emitCD` | `match` | Both encode `1572` with `e_count`/`e_next_charge` on slot 1 and `-1`/`0` on other slots; `emitCD` needs `borrowed` guard |
| `update(now)` | `Update` | `diff` | Go only clears `eNextCharge` inside the `for` loop rather than checking `eCount >= 3` afterward |
| `blocked(action, now)` | `Blocked`, `IsReady` | `match` | Both block while `ready != nil` |
| `interrupt(now)` | `Interrupt` | `match` | Both clear `ready` and emit `1583` (`315401`) |
| `_stage(target, now)` | `markStage` | `match` | Both check `HasBuff(t, now)` and `BuffSource(t) == self.ID` across `MARKS` |
| `on_bullet_hit(flight, target, now)` | `OnBulletHit` | `diff` | Go calls `removeBuffIDs` unconditionally on all 3 marks (bumping `BuffVersions` for absent marks); missing `borrowed` guard |
| `_field(...)` | `spawnField` | `match` | Both call `AddObject`, register field with `end`, and schedule event |
| `_detonate(target, power, gen, now)` | `detonate` | `diff` | Go calls `removeBuffIDs` unconditionally on all 3 marks instead of checking `HasBuff` first |
| `_push(target, start, now)` | `pushTarget` | `diff` | Go calls mutating `target.StopPosition` instead of pure `PeekStopPosition`, and calls `SetMotion` with `dir=0` emitting a duplicate `MoveEvent` |
| `_event(now, kind, data)` | `stepField` + `Cast` (`rain_cast` closure) | `match` | `rain_cast`, `mark_blast`, `root_start`, `rain_start`, `root_tick`, `rain_tick` match Python timing, multipliers, lifesteal, and `ActorsInOrder` snapshot semantics |
| `_flight(flight, now)` | `HandleFlight` | `diff` | Go omits `a.CheckAbsorbed` (Aquaman/Zoro/Tsubasa projectile absorption) and `a.WaterWallRects` (ThuyTinh water wall clamping) before contact resolution |
| `cast(slot, start, dest, target_id, now)` | `Cast`, `HandlesSlot0Cast` | `match` | Guard order, crystal/battle-level CDR, R windup/displacement, E charge consumption, and `Shoot` parameters match |
| *(guild 3300 hook)* | `ReduceENextCharge` | `missing-in-go` | Missing `ENextChargeReducer` for Guild skill `3300` |
| *(Kakashi borrowed E hook)* | `SetBorrowedMode`, `ShiftDeadlines` | `missing-in-go` | Missing `BorrowableBehavior` (`borrowed_e_rules.py` disables `on_bullet_hit`; Kakashi calls `ShiftDeadlines` on donor) |

---

## 2. Go-vs-Python Findings

### High
1. **Missing `CheckAbsorbed` and `WaterWallRects` in `HandleFlight`** (`legolas.go:315-410` vs `battle_runtime.py:449-595`, `legolas_actions.py:221-283`)
   - Python `Arena.tick` runs `_aquaman_absorbs` and `_water_blocked_flight` before dispatching `_flight` (so projectiles hitting a ThuyTinh water wall are clamped to `stepMS` and cancelled after contacts before the wall, and Aquaman/Zoro/Tsubasa `ProjectileAbsorber` intercepts the bullet with `ExpiredBullets`).
   - In Go, `TankActor.FlightStep` delegates to `LegolasBehavior.HandleFlight` *before* `FlightStep`'s own `CheckAbsorbed` / `WaterWallRects` checks. Because `HandleFlight` returned `true` without checking them, Legolas arrows (`315100`, `315201`, `315301`) bypassed both projectile absorption and temporary water walls.
2. **`pushTarget` mutates target via `StopPosition` instead of pure `PeekStopPosition`** (`legolas.go:285` vs `legolas_actions.py:117`)
   - Python's `target.stop_position(now)` is a pure query (`tank_actions.py:135-139`) that does not mutate `target.position` or `target.motion` before checking `if origin != current:` and calling `target.interrupt(now)`.
   - Go called `target.StopPosition(a, nowMS, false)`, which unconditionally overwrites `target.Position` and sets `target.Motion = nil` even when `origin == cur`.
3. **`pushTarget` emits a duplicate `MoveEvent` via `SetMotion(..., dir=0, ...)` and `Direction: 0` via `emitMoveScene`** (`legolas.go:308-312` vs `legolas_actions.py:134-136`)
   - Python `_set_motion` emits no `MoveEvent`; `_push` explicitly emits a single `MoveEvent` at `dest` with `speed=720, dir=8, kind=3`.
   - Go passed `dir=0` to `target.SetMotion`, which emitted an extra `MoveEvent` at `origin` (`Direction: 0`), and then called `kit_helpers.go:emitMoveScene`, which omits `Direction: 8` (emitting `Direction: 0` instead of `8`), producing two malformed `MoveEvent`s for one knockback.

### Medium
4. **Missing `ReduceENextCharge` (`arena.ENextChargeReducer`) for Guild skill `3300`** (`legolas.go` vs `guild_combat.py:287-295`, `guild_combat.go:628-646`)
   - Guild skill `3300` in Python reduces `actor.e_next_charge` directly and runs `actor.update(now)`. In Go, `guild_combat.go` delegates to `ENextChargeReducer.ReduceENextCharge`; without it, `guild_combat.go` only modified `Cooldowns[1].NextCharge`, leaving `t.eNextCharge` unchanged so charge refill never accelerated.
5. **Missing `SetBorrowedMode` (`arena.BorrowableBehavior`) & borrowed `ShiftDeadlines`** (`legolas.go` vs `borrowed_e.py`, `borrowed_e_rules.py:45`, `kakashi.go:1122`)
   - When Kakashi borrows Legolas E (`10000041`), `LegolasBehavior.Cast` called `syncECharge(self)`, overwriting Kakashi's `Cooldowns[1].Charges` and `NextCharge` (not restored by `kakashi.go:1200`). Also `OnBulletHit` must be suppressed when borrowed, and `ShiftDeadlines` must shift `t.eNextCharge` when `t.borrowed` (since `OnSpawn` is skipped on borrowed donors).

### Low
6. **Unconditional mark buff removal in `OnBulletHit` and `detonate`** (`legolas.go:168, 256` vs `legolas_actions.py:72-74, 90-92`)
   - Python checks `if target.has_buff(template, now):` before calling `remove_buff`. Go's `removeBuffIDs` calls `RemoveBuffByTemplate` for all 3 mark IDs unconditionally, incrementing `BuffVersions` and calling `SyncSpeed` for absent buffs.
7. **Deterministic `syncCooldownSlots` iteration, `Update` `eCount >= 3` clear, and `sort.SliceStable` in `HandleFlight`** (`legolas.go:82, 125-132, 346-352`)
   - Iterating `[]int{0, 1, 2, 10}` avoids Go map-order nondeterminism on `Cooldowns`. Clearing `t.eNextCharge` when `t.eCount >= 3` outside the `for` loop matches Python `if self.e_count == 3: self.e_next_charge = 0`. Using `sort.SliceStable` replaces the manual O(N^2) swap loop cleanly.

---

## 3. Fixes Applied

All fixes applied strictly within `server-go/internal/domain/tanks/legolas.go` and verified via `server-go/internal/domain/tanks/legolas_parity_test.go`:
1. Added `a.CheckAbsorbed` and `a.WaterWallRects` pre-contact clamping (`stepMS`, `waterBlocked`, `proj.Pos`) in `HandleFlight`, matching `battle_runtime.py:_aquaman_absorbs` and `_water_blocked_flight`.
2. Updated `pushTarget` to use `target.PeekStopPosition(a, nowMS)` (pure query), `target.SetMotion(a, origin, dest, 720, 8, 3, nowMS)` (`dir = 8`, eliminating the duplicate `MoveEvent`), and direct `arena.MoveEvent{..., Direction: 8, Kind: 3}` (bypassing `kit_helpers.go:emitMoveScene` which leaves `Direction: 0`).
3. Implemented `ReduceENextCharge` on `LegolasBehavior` for Guild skill `3300`.
4. Implemented `SetBorrowedMode` (`borrowed bool`) and `ShiftDeadlines` (for `t.borrowed` donors) and guarded `syncECharge` / `syncCooldownSlots` / `emitCD` / `OnBulletHit`.
5. Guarded mark removal in `OnBulletHit` and `detonate` with `target.HasBuff(tmpl, nowMS)`.
6. Made `syncCooldownSlots` iterate `[]int{0, 1, 2, 10}`, added defensive `if t.eCount >= 3 { t.eNextCharge.Clear() }` in `Update`, and used `sort.SliceStable` in `HandleFlight`.

---

## 4. Shared-File Issues (Deferred to Phase 3)

1. `server-go/internal/domain/arena/actor.go:3497` (`HandleInput` for `MsgCBattleSkill`): truncates `t.PositionAt(nowMS)` to `int(pos.X), int(pos.Y)` in `CastRequest.Start`, whereas Python `tank_actions.py:1844` passes float `self.position_at(now)` to `cast()`.
2. `server-go/internal/domain/tanks/kit_helpers.go:52-60` (`emitMoveScene`): constructs `arena.MoveEvent` without `Direction: 8`, whereas Python `combat_protocol.py:32-33` (`move_event`) always packs `direction = 8`.
3. `server-go/internal/domain/bots/profiles_ai01_20.go:1899-1909`: bot AI01 for `10000041` omits the `legolas_marks` check present in `server/domain/bots/bot_ai01.py:118-125`.

---

## 5. Known Python Bugs (ADR-0005)

1. **`LegolasActions._flight` omits `target.is_untargetable()` check** (`legolas_actions.py:228-235` vs `tank_actions.py:1636`): untargetable enemies can be hit by Legolas arrows (`315100`, `315201`, `315301`). Faithfully preserved in `LegolasBehavior.HandleFlight`.
2. **`LegolasActions._event` omits `target.is_area_targetable()` check** (`legolas_actions.py:148-154, 176-182`): `rain_cast`, `mark_blast`, `root_tick`, and `rain_tick` hit enemies within 144px without checking `is_area_targetable()`. Faithfully preserved in Go.

---

## 6. Skill Description vs Python Discrepancies

1. **Mark Lifesteal on Stages 1 & 2 (`315401` passive)**:
   - *XML (`SkillTemplate_table.xml` 315401)*: States 50% of mark damage converts to HP only under the **3-stack mark** description ("3层魔法印记：对目标及附近敌方单位造成额外200%的物理伤害，魔法印记造成伤害的50%将转化为精灵王子的生命值").
   - *Python (`legolas_actions.py:98`)*: Grants `lifesteal=D('.5')` on stage 1 and stage 2 mark detonations as well as stage 3 `mark_blast`. Go matches Python.
2. **3-Stack Mark Detonation Knockback & 65% Slow (`EffectTemplate_table.xml` 315106/315107)**:
   - *XML (`EffectTemplate_table.xml`)*: `315106` -> `315107` defines a 72px knockback and 65% slow (`315107`, 1000ms) on 3-stack detonation.
   - *Python & XML `szDesc`*: Neither `szDesc` nor `legolas_actions.py` applies knockback or `315107` on 3-stack mark detonation; only `2.0 * power` AoE damage + 50% lifesteal is applied. Go matches Python.
3. **E (`315201`) Secondary Slow (`EffectTemplate_table.xml` 315212)**:
   - *XML (`EffectTemplate_table.xml`)*: `315211` knockback chains to `315212` (`BuffTemplate` `315212`, -50% speed for 1500ms).
   - *Python & XML `szDesc`*: Neither `szDesc` nor `legolas_actions.py` applies `315212` on the 2nd E hit. Go matches Python.
4. **Wall Penetration on E (`315201`) and Space (`315301`)**:
   - *XML (`SkillTemplate_table.xml` 315401)*: Mentions obstacle penetration only for basic attacks ("精灵王子普通攻击可穿透阻挡").
   - *Python (`legolas_actions.py:331`)*: Passes `through_walls=True` for slots 0, 1, and 2 (`315100`, `315201`, `315301`), and `LegolasActions._flight` skips static wall collision for all three. Go matches Python.
