# Tank Parity Review: kirito (`tank_kirito`, ID `10000096`, `KiritoActions` -> `KiritoBehavior`)

- **Python oracle**: `server/domain/actions/kirito_actions.py` (plus `server/domain/battle/melee_common.py`, `server/domain/battle/tank_actions.py`, `server/domain/battle/borrowed_e_rules.py`)
- **Go target**: `server-go/internal/domain/tanks/kirito.go`
- **Go tests**: `server-go/internal/domain/tanks/kirito_parity_test.go`

---

## Function Parity Table

| Python (`KiritoActions`) | Go (`KiritoBehavior`) | Status | Notes |
|---|---|---|---|
| `__init__` | `NewKiritoBehavior` / struct fields | `match` | `ready`, `dash`, `vanish`, `passiveReadyAt` |
| `_cooldown` | `CooldownPacket`, `emitCD` | `diff -> fixed` | Needs `t.borrowed` suppression when borrowed by Kakashi |
| `on_spawn` | `OnSpawn`, `syncCooldownSlots` | `diff -> fixed` | `syncCooldownSlots` ranged over `kiritoSlots` map (non-deterministic `OrderedMap` order); skip spawn buffs/CD if `t.borrowed` |
| `_rescue` | `rescue` | `match` | Sets `passiveReadyAt = now + 30000`, resets slots 1 & 10 CDs to 0, applies `371111` & `371113`, emits CDs + HP |
| `prevent_lethal_hit` | `PreventLethalHit` | `diff -> fixed` | Guard with `!t.borrowed` |
| `commit_hp` | `OnBeforeCommitHP` | `diff -> fixed` | Guard with `!t.borrowed`; matches `hp == 0` rescue path |
| `_empower` | `empower` | `diff -> fixed` | Missing `t.borrowed` suppression (`borrowed_e_rules.py:245` disables `_empower`) |
| `remove_buff` | `RemoveBuff` | `diff -> fixed` | Guard with `!t.borrowed`; `371121` removes `371122` + emits slot 0 CD; `371111` expiry while alive applies `371114` |
| `_hit` | `hit` | `match` | `dealSchoolDamage` + if `HPLoss > 0 && self.Alive` call `empower` |
| `_speed` | `SpeedOverride` | `match` | Returns `0, true` when `ready != nil || vanish != nil` |
| `blocked` | `Blocked` | `match` | `ready != nil || vanish != nil || dash != nil || BaseBehavior.Blocked(...)` |
| `reject_buff` | `RejectBuff` | `match` | Rejects enemy-sourced buffs during `vanish != nil` |
| `cc_immune` | `CCImmune` | `match` | `vanish != nil` (base `TankActor.CCImmune` checks `311313`/`510711`/type `54`) |
| `is_untargetable` / `damage_immune` | `IsUntargetable`, `DamageImmune` | `match` | Returns `true` when `vanish != nil`; `TankActor.DamageImmune` checks `371111` |
| `_end_vanish` | `endVanish` | `match` | Clears `vanish`, removes `371306`, `371401`, `371302`, destroys `objects`, calls `SyncSpeed` |
| `interrupt` | `Interrupt` | `match` | No-op if `vanish != nil && Alive`; interrupts `ready` (`S1583`), clears `dash` (`Position`, `Motion`, `ForcedUntil`, `371201`), ends `vanish` on death, calls `SyncSpeed` |
| `update` | `Update` | `match` | Interrupts `ready` if `SkillSealed(ready.slot)` |
| `handle` (C514 aim) | `HandleInput` | `match` | Updates `vanish.dest` on `MsgCBattleAim` when `vanish.slot == 2` and `SceneID` matches |
| `_blade`, `_flight` | `HandleFlight` | `match` | Uses `piercingStep(..., pierce=false, 36.0)`; `371131` with `current` applies `0.25` lifesteal and `371132` on HP loss |
| `_carry` | `carry` | `match` | Checks `!Alive || CCImmune`, `PeekStopPosition`, `WallContact(..., 36)`, `Interrupt`, `S1554`, `SetMotion(..., 1200, 8, 1)`, `371221`, move scene, `stepWall` |
| `_event('kirito_arrival_visual')` | `Cast` slot 10 `450ms` callback | `match` | `RemoveObject(visObj, destroyed=vanish == cast && alive)` |
| `_event('kirito_wall')` | `stepWall` | `match` (with shared-file gap) | Checks `tgt.Motion != carried.mRef`, wall impact `1.45*power`, `371232`, `RestoreHP(power)` + `empower` if alive & same gen. `accept_water_reclip` deferred to Phase 3 shared files |
| `_event('kirito_dash')` | `stepDash` | `match` | `ActorContact`, `_hit(power)`, `Finished()` break, `carry`, end removes `371201` |
| `_event('kirito_blink')` | `Cast` slot 10 `50ms` callback | `match` | `BlinkDestination`, `vanish`, `371401`, move kind 5, `371402` (700ms), `371404` (vanish obj), `500ms` land |
| `_event('kirito_land')` | `Cast` slot 10 `550ms` callback | `match` | `endVanish`, `areaEnemyTargets(..., 144)`, `371405`, `hit(1.27*power)` |
| `_event('kirito_cut')` | `Cast` slot 2 `idx*100ms` callbacks | `match` | 15 cuts (`0..14`) radius `216`, divided `0.4*power / len(tgts)`, buffs `371312, 371313, 371314`; at `idx == 14` emits `371321` ready=1 |
| `_event('kirito_final')` | `Cast` slot 2 `1500ms` callback | `match` | `endVanish`, emits `371321`, `inStripEnemyTargets(..., 224, 300)`, divided `1.75*power` physical + `0.2*missing` true, buffs `371305, 371307`, `371308` (100ms) |
| `cast` | `Cast` | `diff -> fixed` | `PrepareDisplacement` `body` vs `start` handling in slots 1, 2, 10 |

---

## Go-vs-Python Findings

### High
1. **Missing `BorrowableBehavior` (`SetBorrowedMode`) support (`borrowed_e_rules.py:245`)**:
   - Python `server/domain/battle/borrowed_e_rules.py:245` disables `_empower` (`10000096: ('_empower',)`), and `borrowed_e_rules.go:71` lists `10000096: {DisabledPassives: []string{"_empower"}}`.
   - `KiritoBehavior` did not implement `SetBorrowedMode(bool)`, so when Kakashi (`10000055`) borrows Kirito's E (`371201`), `KiritoBehavior.empower` still ran on Kakashi — applying `371121..371124` and emitting Kirito's slot 0 `371131` cooldown packet.

### Medium
2. **`Cast` slots 1, 2, 10 `PrepareDisplacement` `body` vs `start` handling (`kirito.go:418, 451-453, 515-517`)**:
   - Python `kirito_actions.py:383-384, 403-404, 424-425` uses `body if stopped else start`, keeping `req.Start` when `prepare_displacement` did not stop an active forced/non-walk motion.
   - Go unconditionally overwrote `body` / `self.Position` with `PrepareDisplacement` / `intPoint(self.PositionAt(nowMS))`.

### Low
3. **Non-deterministic map iteration in `syncCooldownSlots` (`kirito.go:81`)**:
   - Iterating `range kiritoSlots` populates `self.Cooldowns` (`OrderedMap`) in randomized Go map order instead of deterministic `[0, 1, 2, 10]` order.

*(Note: Phase 1 note verified: `kirito.go:492` already uses `inStripEnemyTargets(ar, cur, cast.start, cast.dest, 224, 300, dueMS)` matching Python `in_strip(t.position_at(now), start, dest, 224, 300)`.)*

---

## Fixes Applied

1. Added `borrowed bool` and `SetBorrowedMode(borrowed bool)` to `KiritoBehavior`, suppressing `empower()`, `OnSpawn()` passive buffs/CD, `PreventLethalHit()`, `OnBeforeCommitHP()`, `RemoveBuff()` passive hooks, and `CooldownPacket()`/`emitCD()` when `t.borrowed` is true.
2. Updated `Cast()` slots 1, 2, and 10 to use `hadForced` + `PrepareDisplacement` matching Python's `body if stopped else start` semantics.
3. Updated `syncCooldownSlots()` to iterate deterministically over `[]int{0, 1, 2, 10}`.
4. Expanded `kirito_parity_test.go` with end-to-end tests covering:
   - Basic attack & empowered 5-blade fan (`371100` + 4x `371131` with 25% lifesteal & stacking `371132` penetration, `371122` fire interval, `371121` expiry/consumption)
   - Passive lethal-hit prevention (`371111` 1.5s immunity -> `371114` 28.5s debuff, resets E & R cooldowns, 30s passive CD, `OnBeforeCommitHP(0)` path)
   - E dash (`371201`), enemy carry (`371221`), wall impact (`1.45*power` + `371232` stun + `power` heal + empower), and stun interruption
   - Space (`371301`): 15-cut AoE (`216px` radius, damage sharing, `371312/371313/371314` 100% anti-heal), `C514` aim steering during vanish, `inStrip(224, 300)` final hit (`1.75*power` physical + `20%` missing HP true + `371305` knockup), untargetable/immune during vanish
   - R (`371401`): 50ms windup (`IsReady()`, `SpeedOverride(0)`, silence interrupt `S1583`), 500ms blink vanish (`371401`, `371411`/`371402`/`371404` objects), 144px landing (`1.27*power` + `371405` 1s root)
   - Borrowed E (`SetBorrowedMode(true)`) suppressing `_empower`
   - Pause/resume `ShiftAll` across dash/carry/passive deadlines & `ValidateNoUnregisteredTimeFields`

---

## Shared-File Issues (Deferred to Phase 3)

1. **`accept_water_reclip` / `WaterMotionReclip` (`arena/actor.go`, `tanks/thuytinh.go`, `tanks/kit_helpers.go`)**:
   - Python `kirito_actions.py:208` calls `accept_water_reclip(target, cast)` in `kirito_wall` when ThuyTinh's water wall re-clips a carried `kind=1` motion, continuing the carry and setting `wall=True`. Go `TankActor` and `thuytinh.go` do not yet record `WaterMotionReclip` lineage, so `kirito.go:312` cancels `371221` whenever `tgt.Motion != carried.mRef`.
2. **Shared `attack_key` on `FlightProjectile` (`arena/actor.go`, `arena/behavior.go`)**:
   - Python `kirito_actions.py:357-379` passes a shared `attack_key` across `371100` and the four `371131` shots for `guild_combat.extra_shots` / `map_objects.enhance_shot`. Go `arena.Shoot` / `FlightProjectile` lacks an `AttackKey` field.
3. **`RemoveBuff` `expired bool` parameter (`arena/behavior.go`, `arena/actor.go`)**:
   - Python `remove_buff(..., expired=False)` distinguishes natural expiry (`expired=True`) from manual removal when checking `template == 371111 and expired and self.alive`. Go `TankBehavior.RemoveBuff` lacks `expired bool` and approximates via `buff.End.Active && nowMS >= buff.End.AtMS`.

---

## Known Python Bugs (ADR-0005)

1. **`kirito_wall` executes damage & stun even if Kirito died during carry (`kirito_actions.py:217-221`)**:
   - Python only checks `self.alive and self.generation == cast['source_generation']` for `restore_hp` and `_empower`, still dealing `1.45 * power` damage and applying `371232` stun if Kirito is dead at wall impact. Faithfully preserved in Go.
2. **`kirito_final` evaluates `missing = target.max_hp - target.hp` before the 175% physical hit (`kirito_actions.py:320-325`)**:
   - The 20% missing-HP true damage scales off pre-physical-hit HP rather than post-physical-hit HP (and if the physical hit kills the target, the true damage hit is skipped). Faithfully preserved in Go.

---

## Skill Description vs Python Discrepancies

1. **Buff `371314` (`星爆气流斩` anti-heal) XML `szBuffDesc` vs XML values & Skill `371301` `szDesc`**:
   - Buff `371314` `szBuffDesc` states *"受到的治疗和护盾效果降低30%"* ("healing and shield effects received reduced by 30%"), whereas `BuffTemplate_table.xml` sets `nTypeParam=21, fEffectValA=-1` (-100% healing received, matching Skill `371301` `szDesc` *"受到的治疗效果降低100%"*), and shields are not reduced by `371314` in Python or Go.
2. **Buff `371122` (`四方斩` attack speed) vs Skill `371401` `szDesc`**:
   - Skill `371401` `szDesc` omits the attack speed bonus, and Buff `371122` `szBuffDesc` states *"攻速提升100%"*, whereas `BuffTemplate_table.xml` sets `fEffectValA=3` (+300% attack speed, i.e., 1/4 fire interval). Python & Go use XML `fEffectValA=3`.
3. **Buff `371132` (`四方斩` armor penetration) vs Skill `371401` `szDesc`**:
   - Skill `371401` `szDesc` states *"叠加桐人10%的物理穿透"* ("10% physical penetration per stack"), whereas `BuffTemplate_table.xml` sets `nTypeParam=8` (percentage bonus to `iCentesis`, flat armor penetration stat, rather than `nTypeParam=34` percentage armor penetration). Python & Go follow XML `nTypeParam=8`.
4. **Skill `371401` (`雷霆天降`) landing radius & `371301` (`星爆气流斩`) cut radius**:
   - Skill `371401` XML specifies `iSelectRange=120`, while Python `kirito_actions.py:282` uses `144` px (`<= 144`).
   - Skill `371301` / `371321` XML specifies `iRange=224, iSelectRange=224`, while Python `kirito_actions.py:293` uses `216` px for the 15 cuts and `224 x 300` strip for `kirito_final`.
5. **Skill `371201` (`音速冲击`) wall-impact heal**:
   - Skill `371201` XML `szDesc` states *"自身还将回复100%的生命值"* (ambiguous wording), which Python implements as `restore_hp(cast['power'], now)` (100% of Kirito's `iAttack`), and also triggers `_empower` unconditionally on wall impact (`kirito_actions.py:221`).
