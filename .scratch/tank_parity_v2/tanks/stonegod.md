# Tank Parity Report: `stonegod` (`10000109` / `StoneGodActions`)

- **Python Oracle**: `server/domain/actions/stonegod_actions.py` (plus `server/domain/battle/tank_actions.py`, `server/domain/battle/melee_common.py`, `server/domain/bots/bot_ai16.py`)
- **Go Implementation**: `server-go/internal/domain/tanks/stonegod.go`
- **Go Tests**: `server-go/internal/domain/tanks/stonegod_parity_test.go`
- **XML Reference**: `TankBaseTemplate_table.xml` (`10000109`), `SkillTemplate_table.xml` (`384100..384421`), `BuffTemplate_table.xml` (`384101..384432`)

---

## Function Parity Table

| Python (`stonegod_actions.py`) | Go (`stonegod.go`) | Status | Notes |
|---|---|---|---|
| `SLOTS`, `BURROW`, `STORM` | `stoneSlots`, `stoneBurrow`, `stoneStorm` | `match` | Exact template IDs and slot mappings `{0:384100, 1:384201, 2:384301, 10:384401}`. |
| `__init__` | `NewStoneGodBehavior`, `StoneGodBehavior` | `match` | `ready`, `burrow`, `storm`, `dash`, `attach` initialized nil. |
| `_cooldown(slot, changed)` | `CooldownPacket`, `emitCD` | `match` | Slot 1 -> `384211` while `now < phaseEnd`; slot 10 -> `384421` while `storm.count == 5`. |
| `on_spawn(now)` | `OnSpawn`, `stepShield` | `match` | Clears state, queues 3000ms `384111` shield loop, applies `384101` & `384103`, emits S1579/S1572 for all slots. |
| `blocked(action, now)` | `Blocked` | `diff` | Go had extra `action == "skill:1"` exception not present in Python `blocked()` (dead code since `Cast` already checks `!e2`). |
| `_speed(now)` | `SpeedOverride` | `match` | Returns `0` while `ready`, `burrow`, or `attach` is active. |
| `is_untargetable()` | `IsUntargetable` | `match` | `attach != nil \|\| (HasBuff(384208) && !types[32])`. |
| `cc_immune(now, slow=False)` | `CCImmune` | `match` | `attach != nil`. |
| `is_area_targetable()` | `IsAreaTargetable`, `AreaTargetableWhileUntargetable` | `match` | `attach == nil && (burrow != nil \|\| base)`. (Note shared `baseUntargetable` fog nuance in `actor.go`.) |
| `reject_buff(row, source, now)` | `RejectBuff` | `match` | Rejects enemy buffs while `attach != nil`. |
| `position_at(now)` | `PositionOverride` | `diff` | Go checked `attachedTarget.Alive`, whereas Python only checks `target` and `target.generation == cast['target_generation']`. |
| `_end_storm(now)` | `endStorm` | `match` | Clears `storm`, sets slot 10 6000ms CDR, removes `STONE_STORM` buffs, emits CD packets. |
| `_end_burrow(now)` | `endBurrow` | `match` | Clears `burrow`, sets slot 1 8000ms CDR, removes `STONE_BURROW` buffs, emits CD packets. |
| `_end_attach(now, burst=True)` | `endAttach` | `diff` | (1) `attach = nil`/position/immune mutated after `tgt.RemoveBuffByTemplate` instead of before; (2) AoE enemy/ally radius snapshot taken before loop instead of per-target inside loop. |
| `on_target_death(target, now)` | `OnTargetDeath` | `match` | Calls `endAttach(..., burst=true)` when attached target dies. |
| `interrupt(now)` | `Interrupt` | `diff` | `self.ForcedUntil.Clear()` instead of `Set(nowMS)` (functionally equivalent for `< AtMS`). |
| `on_control(source, template, now)` | `OnControl` | `diff` | `buffRow` without fallback to `buff.EffectType` when catalog is nil. |
| `_flight(flight, now)` | `HandleFlight` | `match` | `384100` (pierce=false) and `384421` (pierce=true, applies `384422` + `384423`). |
| `_emerge(cast, now)` | `emerge` | `diff` | `stepFall` closure captured raw `fin := nowMS + 1000` instead of a registered `arena.Deadline` (breaks under `ShiftAll`). |
| `_event(..., 'stone_shield', ...)` | `stepShield` | `match` | Re-queues +3000ms and adds `0.05 * maxHP` shield `384111`. |
| `_event(..., 'stone_burrow', ...)` | `Cast` (slot 1 queue) | `match` | 5% missing HP heal every 500ms, `384208/384217/384218` at +1000ms, CD revert at `phaseEnd`, auto-emerge object `384213` at +3500ms. |
| `_event(..., 'stone_emerge', ...)` | `emerge` | `diff` | See `_emerge` above. |
| `_event(..., 'stone_fall', ...)` | `emerge` (`stepFall`) | `diff` | Raw `fin` not shifted on `ShiftAll`. |
| `_event(..., 'stone_storm', ...)` | `stepStorm` | `diff` | `areaEnemyTargets(..., 192)` pre-filtered before hit loop instead of evaluating `cur.PositionAt(dueMS)` & distance per target inside loop. |
| `_event(..., 'stone_storm_end', ...)` | `stepStorm` (inline queue) | `match` | Calls `endStorm` if `t.storm == cast`. |
| `_event(..., 'stone_cast', ...)` | `Cast` (windup queue) | `diff` | Space dash called `cur.SetMotion(..., 960, 0, 3, dueMS)` with `dir=0`, emitting a duplicate `MoveEvent` before `emitMoveScene(..., 960, 3)`. |
| `_event(..., 'stone_dash', ...)` | `stepDash` | `diff` | Filtered `tgt.IsNPC` only instead of also guarding `IsMapObject \|\| IsSummon \|\| IsBase`. |
| `_event(..., 'stone_attach', ...)` | `stepAttach` | `diff` | Enemy `0.35 * power` tick used `dealSchoolDamage` (`Periodic: false`) instead of `Periodic: true`. |
| `cast(slot, start, dest, target_id, now)` | `Cast` | `diff` | Emitted `t.emitCD(a, self, slot, false, nowMS)` unconditionally even when `a.ActiveCaster == self` (`executeCast` emits a second `S1572`). |
| — | `HandlesSlot0Cast`, `IsReady` | `extra-in-go` | Required Go `arena.TankBehavior` / `IsChannelingOrReady` interface hooks. |

---

## Go-vs-Python Findings

### High Severity
1. **`stepAttach` enemy damage tick missing `Periodic: true` (`stonegod.go:426`)**
   - Python (`stonegod_actions.py:395`): `self.damage(cast['power'] * D('.35'), now, target=target, periodic=True)[0]`.
   - Go (`stonegod.go:426`): used `dealSchoolDamage(...)` which leaves `DamageOptions.Periodic == false`.
   - Impact: Non-periodic hit blocks/triggers (e.g., Panda E `303111`, NightWing dodge, Sasuke ward, Zhuge guard) wrongly intercept StoneGod's attach DoT.

2. **`emerge` (`stone_fall`) uses unregistered raw `fin := nowMS + 1000` (`stonegod.go:285-301`)**
   - Python schedules `stone_fall` with `now + 1000` on the arena queue clock; Go `ShiftAll(deltaMS)` shifts `a.pending` queue `dueMS` by `deltaMS`, but did NOT shift the captured local `fin := nowMS + 1000` in `stepFall`.
   - Impact: Pausing/resuming (`ShiftAll`) during the 1s knockup (`384222`) causes `dueMS >= fin` immediately, applying the 2s 50% slow (`384223`) too early (or delaying it on negative shift).

### Medium Severity
3. **`stone_cast` Space dash passes `dir = 0` to `SetMotion` (`stonegod.go:585`)**
   - `cur.SetMotion(..., 960, 0, 3, dueMS)` emits a `MoveEvent` at `cStart` with `Direction: 0`, and line 593 emits a second `MoveEvent` at `Dest` with `Direction: 8`. Python `_set_motion` emits nothing and line 319 emits only `MoveEvent(dest, 960, 3)` (`dir=8`).

4. **Duplicate `S1572` cooldown packets in `Cast` (`stonegod.go:463, 483, 543, 598`)**
   - `TankActor.executeCast` (`actor.go:3543`) emits `t.Behavior.CooldownPacket(a, t, req.Slot, nowMS)` whenever `Cast` returns `true` and emits output. Calling `t.emitCD(a, self, slot, false, nowMS)` unconditionally inside `Cast` doubles every `S1572` packet. Guarding with `if a.ActiveCaster != self` preserves direct-`Cast` callers while avoiding duplicate packets through `HandleInput`/`ExecuteCast`.

5. **Pre-loop AoE distance filtering in `endAttach` and `stepStorm` (`stonegod.go:197, 201, 317`)**
   - Python snapshots `enemies(self, area=True)` (and `actors.values()` for allies) and evaluates `math.dist(...)` inside the loop per target, after prior targets' damage/death listeners run. Evaluating distance inside the loop (and checking `tgt.Alive` / `ally.Alive`) preserves Python's re-entrancy semantics.

### Low Severity
6. **`PositionOverride` checks `attachedTarget.Alive` (`stonegod.go:60`)**
   - Python `position_at` only checks `target` and `target.generation == cast['target_generation']`, allowing `position_at` to return the target's death position even after `target.alive` becomes `False`.

7. **`endAttach` state mutation ordering (`stonegod.go:179-191`)**
   - Python clears `self.attach`, restores `damage_immune`, and updates `self.position` / `self.motion` before calling `target.remove_buff(...)`.

8. **Minor parity cleanups (`Blocked`, `Interrupt`, `OnControl`, `stepDash`)**
   - Remove dead `action == "skill:1"` check in `Blocked`.
   - Use `self.ForcedUntil.Set(nowMS)` in `Interrupt` to match `self.forced_until = now`.
   - Add `buff.EffectType` fallback in `OnControl` when `a.Catalog == nil`.
   - Exclude `tgt.IsMapObject || tgt.IsSummon || tgt.IsBase` alongside `tgt.IsNPC` in `stepDash`.

---

## Fixes Applied

Applied to `server-go/internal/domain/tanks/stonegod.go` and covered by regression tests in `server-go/internal/domain/tanks/stonegod_parity_test.go`:

1. Updated `stepAttach` to call `cur.Damage(..., arena.DamageOptions{School: combatmath.SchoolPhysical, SkillID: 384331, Periodic: true}, dueMS)` so attach ticks use `Periodic: true`.
2. Replaced raw `fin := nowMS + 1000` in `emerge`'s `stepFall` with `var finDL arena.Deadline; finDL.Set(nowMS + 1000); a.RegisterDeadline(&finDL)` so `ShiftAll` properly shifts `stone_fall`.
3. Changed `cur.SetMotion` direction argument in `Cast` Space dash windup from `0` to `8` so only the single Python-matching `MoveEvent(dest, 960, 3)` is emitted.
4. Guarded `t.emitCD(a, self, slot, false, nowMS)` with `if a.ActiveCaster != self` in `Cast` to avoid duplicate `S1572` packets when invoked via `executeCast`.
5. Updated `endAttach`, `emerge`, and `stepStorm` to query all alive targets (`-1` radius) and evaluate distance inside the hit loop (`!tgt.Alive || dist > radius`).
6. Removed `attachedTarget.Alive` check from `PositionOverride`, reordered `endAttach` mutations before target buff removal, removed dead `"skill:1"` exception in `Blocked`, used `self.ForcedUntil.Set(nowMS)` in `Interrupt`, added `buff.EffectType` fallback in `OnControl`, and excluded `IsMapObject || IsSummon || IsBase` in `stepDash`.

---

## Shared-File Issues (Deferred to Phase 3)

1. **`server-go/internal/domain/bots/profiles_ai01_20.go:398, 2909`**:
   - `AICanRecover` and AI16 skill choice check `!actor.HasBuff(384201, nowMS) && !actor.HasBuff(384301, nowMS)`. In combat, `384201` only lasts 1000ms (out of 4000ms burrow) and `384301` is a skill ID, not a buff ID (`384302`/`384311` are the dash/attach buffs), whereas Python `bot_ai16.py:57-58` checks `actor.burrow or actor.attach`.
2. **`server-go/internal/domain/arena/actor.go:898-909` (`IsAreaTargetable`)**:
   - Python `StoneGodActions.is_area_targetable()` returns `not self.attach and (bool(self.burrow) or super().is_area_targetable())`, which keeps burrowed StoneGod area-targetable even while in allied fog (`358902`). Go `TankActor.IsAreaTargetable` rejects `baseUntargetable` (`358902` / stasis) before checking `AreaTargetableWhileUntargetable`.

---

## Known Python Bugs (ADR-0005)

1. **`stone_storm` multi-hit counting in a single tick (`stonegod_actions.py:256-282`)**:
   - `cast['count']` increments once per enemy taking `hp_loss > 0` within the same 500ms tick (so hitting 5 enemies in one tick immediately unlocks R2 `384421`), and `cast['phase_end']` is initialized to `now + 3000` at storm start.
2. **`_end_attach` shields StoneGod itself (`stonegod_actions.py:134-142`)**:
   - Iterates `self.arena.actors.values()` for `ally.camp == self.camp`, which includes StoneGod itself in receiving the 20% max-HP `384343` shield.
3. **`piercing_step` damage options (`stonegod_actions.py:175`)**:
   - Calls `self.damage(f['raw'], due, target=target, basic=f['basic'])[0]` without forwarding `attacker_ap`, `source_generation`, or `lifesteal` from the `flight` dict.
4. **`e2` allows `start == dest` while `slot 0`, `slot 2`, and `r2` reject `start == dest` (`stonegod_actions.py:424-426`)**:
   - Preserved faithfully in Go.

---

## Skill Description vs Python Discrepancies

1. **`SkillTemplate_table.xml` `[384101]` (`守护之铠`)**:
   - XML `szDesc` describes an unrelated energy/rage passive ("能量随着时间逐渐降低...每10点能量将提升5%的伤害和移动速度...击杀目标将会减少所有技能冷却25%...").
   - Actual implemented passive (matching `[384401]` `szDesc` and `BuffTemplate_table.xml` `384101`/`384103`/`384111`) is missing-HP skill damage reduction up to 60% (`384101`) + periodic 5% max-HP shield every 3s (`384103`/`384111`).
2. **`BuffTemplate_table.xml` `[384102]` (`守护之铠` CC reduction)**:
   - Exists in XML (`nTypeParam=24, fFixParam=-0.6`), but Python `on_spawn` never applies `384102` (only `384101` and `384103`).
3. **`BuffTemplate_table.xml` `[384223]` (`钻地/钻出` slow)**:
   - XML `BuffTemplate` specifies `iPersistTime=3000`, `fEffectValA=-0.75`, `fTimeEffectValA=0.05`. Python matches Skill `384201`/`384211` `szDesc` ("落地后的2秒内移动速度降低50%") by overriding duration to `2000`ms and speed delta to constant `-0.5`.
4. **`SkillTemplate_table.xml` `[384421]` (`滚岩`) / `szKillerTips`**:
   - `szKillerTips` and `[384401]` `szDesc2` say "击飞" (knockup), `[384421]` `szDesc` says "眩晕1秒" (stun 1s); Python applies `384422` (`nEffectType=30`, 1s knockup/stun).
5. **`BuffTemplate_table.xml` `[384336]` (`岩魂怒铠` CC immunity)**:
   - `szBuffDesc` says "持续2秒" while XML `iPersistTime=550` (refreshed every 500ms while attached).
6. **`BuffTemplate_table.xml` `[384432]`**:
   - Exists in XML ("无法再叠加层次") but is unused by Python (`storm['count'] < 5` + `384431` handles the cap directly).
