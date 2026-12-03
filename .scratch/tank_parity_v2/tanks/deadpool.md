# Tank Parity Review: `deadpool` (`tank_deadpool`, `tank_id=10000070`)

- **Python Oracle**: `server/domain/actions/deadpool_actions.py` (`DeadpoolActions`, lines 1-370)
- **Go Implementation**: `server-go/internal/domain/tanks/deadpool.go` (`DeadpoolBehavior`, lines 1-474)
- **Go Tests**: `server-go/internal/domain/tanks/deadpool_parity_test.go`
- **Cross-Package References Checked**:
  - `server/domain/battle/tank_actions.py` (buffs `344103`, `344110`, `344113`, `344207`, `344211`, `cleanse`, `defense_buff`, `damage_immune`, `damage`, `commit_hp`, `attr_bonus`)
  - `server/domain/battle/melee_common.py` (`prepare_displacement`, `accept_water_reclip`, `aimed`, `enemies`)
  - `server/domain/battle/kakashi_borrowing.py` & `server-go/internal/domain/tanks/borrowed_e_rules.go` (`10000070` pending bullet check)
  - `server/domain/battle/quanvu_hint.py` (`10000070` `rebirth` / `344101` hint)
  - `server-go/internal/domain/arena/actor.go` & `server-go/internal/domain/arena/arena.go`
  - `data/xmlpack/SkillTemplate_table.xml`, `BuffTemplate_table.xml`, `EffectTemplate_table.xml`

---

## 1. Function Parity Table

| Python (`deadpool_actions.py`) | Go (`deadpool.go`) | Status | Notes |
|---|---|---|---|
| `SLOTS` (`{0: 344100, 1: 344201, 2: 344301, 10: 344101}`) | `deadpoolSlots` | `match` | Exact slot -> skill template mapping |
| `__init__` (`ready`, `rebirth`, `mark`) | `NewDeadpoolBehavior`, `DeadpoolBehavior` | `match` | Zero-initialized pointers |
| `—` (Python fallback) | `HandlesSlot0Cast()` | `extra-in-go` | Required so rejected slot 0 (`start == dest`) does not fall back to generic basic shot |
| `—` (Python `bool(actor.ready or actor.rebirth)`) | `IsReady()` | `extra-in-go` | Exposes `t.ready != nil || t.rebirth != nil` for `IsChannelingOrReady()` |
| `—` | `syncCooldownSlots` | `extra-in-go` | Populates `Cooldowns` map for slots `0, 1, 2, 10` on spawn |
| `_cooldown(slot, changed)` | `CooldownPacket`, `emitCD` | `diff` | `emitCD` did not clamp `max64(0, end)` before casting to `uint64` (low); `executeCast` emits an extra `S1572` on E follow-up recast (shared `actor.go`) |
| `on_spawn(now)` | `OnSpawn` | `match` | Clears `ready`/`rebirth`/`mark`, emits slot 1 changed cooldown |
| `attr_bonus(attributes, now)` | `AttrBonus` | `diff` | Minor: Go iterates `self.Buffs.Values()` without checking active expiry directly and allocates slice; `BuffByTemplate(344112, nowMS)` is cleaner |
| `_speed(now)` | `SpeedOverride` | `match` | Returns `0, true` during `rebirth`, delegates otherwise |
| `blocked(action, now)` | `Blocked` | `match` | Blocks all actions during `rebirth`, `"attack"` during `ready` |
| `reject_buff(row, source, now)` | `RejectBuff` | `match` | Rejects enemy-sourced buffs during `rebirth` |
| `cc_immune(now, *, slow=False)` | `CCImmune` | `match` | Immune to all CC (including slows) during `rebirth` |
| `is_untargetable()` / `is_area_targetable()` | `IsUntargetable` (+ `BaseBehavior.IsAreaTargetable`) | `match` | Untargetable and not area-targetable during `rebirth` |
| `damage_immune(...)` | `DamageImmune` | `match` | Damage immune during `rebirth` (plus `344103` in `actor.go`) |
| `restore_hp(amount, now)` | `HealBlocked` | `match` | Healing blocked during `rebirth` |
| `commit_hp(hp, now, *, critical)` | `OnBeforeCommitHP` | `diff` | Shared `actor.go` hook runs before `HP=1` update and emits `SceneUpdate.HP` on no-op `hp < HP` during `rebirth`; internal Go logic matches rescue & 1000ms `deadpool_return` |
| `interrupt(now)` | `Interrupt` | `match` | Clears `ready` and emits `S1583(self.ID, 344202)` |
| `on_control(source, template, now)` | `OnControl` | `diff` | Only checked XML `nEffectType`, ignoring `buff.EffectType` when catalog is absent (low) |
| `remove_buff(template, now, *, expired)` | `RemoveBuff` | `match` | Clears `t.mark = nil` and emits slot 1 changed cooldown when `344212` is removed |
| `_marked_target(now)` | `markedTarget` | `match` | Validates target alive, generation, buff `344211`, and buff version |
| `update(now)` | `Update` | `diff` | If `344212` is already absent from `self.Buffs`, `removeBuffIDs` does not call `RemoveBuff` hook, leaving `t.mark` non-nil (medium) |
| `on_bullet_hit(flight, target, now)` | `OnBulletHit` | `match` | Applies `344211`, verifies source/presence, sets `t.mark`, applies `344212`, emits slot 1 changed cooldown |
| `_push(target, start, power, now)` | `pushTarget` | `diff` | **Critical**: calls `SetMotion(..., dir=0, ...)` which emits duplicate `MoveEvent`, plus `emitMoveScene` emits a second one. **High**: calls mutating `StopPosition` instead of pure `PeekStopPosition` before `Interrupt` |
| `_event` (`deadpool_return`) | `OnBeforeCommitHP` closure | `match` | Clears `rebirth`, removes `344103`/`344104`, commits `0.5 * MaxHP`, applies `344106, 344108..344113`, spawns object `344107` expiring in 1000ms, syncs speed |
| `_event` (`deadpool_recast`) | `Cast` follow closure | `match` | Blinks to `BlinkDestination`, emits `MoveEvent(kind=5)` + `SkillEvent(344202)`, deals `0.25 * (MaxHP - HP)` true damage, applies `344204`, `344205`, `344207`, `344206` |
| `_event` (`deadpool_push`) | `stepPush` | `diff` | Missing `accept_water_reclip` support when `tgt.Motion != cast.motion` (shared-layer gap with `thuytinh.go` / `arena/`) |
| `cast(slot, start, dest, target_id, now)` | `Cast` | `match` | Slot validation, E follow-up recast (`follow`), slot 0/1 projectile (`ThroughWalls: slot == 1`, `1.85 * power` on E), slot 10 (`344101`), slot 2 (`3.58 * power` + `pushTarget`) |

---

## 2. Go-vs-Python Findings (by Severity)

### Critical
1. **Duplicate `MoveEvent` emitted on Space (`344301`) knockback (`deadpool.go:278, 294`)**
   - `pushTarget` calls `target.SetMotion(a, pos, dest, 720, 0, 1, nowMS)`. Because `dir = 0 != 8`, `TankActor.setMotionClipped` (`actor.go:645`) appends `MoveEvent{Owner: target.ID, X: startPt.X, Y: startPt.Y, Speed: 720, Direction: 0, Kind: 1}`. Then `deadpool.go:294` calls `emitMoveScene(a, target, intPoint(target.Motion.Dest), 720, 1)`, emitting a **second** `MoveEvent` with `Dest`.
   - Python (`deadpool_actions.py:168, 184`) does not emit a `MoveEvent` in `_set_motion` and emits only one `MoveEvent` with `target.motion[1]` (`dest`).
   - **Fix**: Pass `dir = 8` to `target.SetMotion(a, pos, dest, 720, 8, 1, nowMS)`.

### High
2. **Mutating `StopPosition` called instead of pure query `PeekStopPosition` in `pushTarget` (`deadpool.go:257`)**
   - Python `deadpool_actions.py:154-167` calls pure query `stop_position(now)`, and only clears `target.motion = None` before `target.interrupt(now)` if `pos != current`.
   - Go `deadpool.go:257` calls `target.StopPosition(a, nowMS, false)`, which unconditionally sets `target.Position = clipped` and `target.Motion = nil` even when `pos == cur`, clearing `target.Motion` before `target.Behavior.Interrupt(a, target, "push", nowMS)` runs.
   - **Fix**: Use `target.PeekStopPosition(a, nowMS)`.

### Medium
3. **`Update` leaves `t.mark` stale if buff `344212` is already absent from `self.Buffs` (`deadpool.go:228-230`)**
   - In Python `deadpool_actions.py:102-107, 126-127`, `self.remove_buff(344212, now)` unconditionally clears `self.mark = None` and returns `[self._cooldown(1, True)]` even if `344212` was already absent from `active_buffs`.
   - In Go `deadpool.go:228-230`, `removeBuffIDs(a, self, nowMS, 344212)` uses `RemoveBuffByTemplate`, which does not invoke `DeadpoolBehavior.RemoveBuff` if `344212` is not in `self.Buffs` (`actor.go:459-505`), leaving `t.mark != nil` and slot 1 stuck on `344202`.
   - **Fix**: In `Update`, if `!self.RemoveBuffByTemplate(a, 344212, nowMS)`, explicitly clear `t.mark = nil` and call `t.emitCD(a, self, 1, true, nowMS)`.

### Low
4. **`AttrBonus` uses `self.Buffs.Values()` slice allocation (`deadpool.go:106-111`)**
   - **Fix**: Use `if b, ok := self.BuffByTemplate(344112, nowMS); ok` to avoid allocating a slice and directly verify active state.
5. **`OnControl` ignores `buff.EffectType` (`deadpool.go:202`)**
   - **Fix**: Read `buff.EffectType` first and fall back to XML lookup only if `0`.
6. **`emitCD` does not clamp `max64(0, end)` (`deadpool.go:93`)**
   - **Fix**: Pass `max64(0, end)` to `emitCooldownSlot` (matching `CooldownPacket`).

---

## 3. Fixes Applied

*(Applied to `server-go/internal/domain/tanks/deadpool.go` after writing this report)*:
1. Changed `target.SetMotion(a, pos, dest, 720, 0, 1, nowMS)` to `dir = 8` in `pushTarget` so only the single `emitMoveScene` (`dest`, `speed=720`, `kind=1`) is emitted.
2. Changed `target.StopPosition(a, nowMS, false)` to `target.PeekStopPosition(a, nowMS)` in `pushTarget` so `target.Motion` is only cleared before `Interrupt` when `pos != cur`.
3. Updated `Update` to clear `t.mark = nil` and call `t.emitCD(a, self, 1, true, nowMS)` even if `RemoveBuffByTemplate(a, 344212, nowMS)` returns `false`.
4. Simplified `AttrBonus` to use `self.BuffByTemplate(344112, nowMS)`.
5. Updated `OnControl` to check `buff.EffectType` before falling back to `buffRow`.
6. Clamped `max64(0, end)` in `emitCD`.

---

## 4. Shared-File Issues (Deferred to Phase 3)

1. **`accept_water_reclip` missing in `arena/` & `thuytinh.go` (`deadpool.go:308-311`)**:
   Python `deadpool_actions.py:246-256` adopts a water-wall reclipped `kind=1` motion via `melee_common.accept_water_reclip(target, cast)` and marks `cast['wall'] = True` (causing wall impact damage + `344307` stun). Go `TankActor` and `thuytinh.go` do not record `water_motion_reclip`, so `stepPush` treats any `tgt.Motion != cast.motion` change as an external interruption and ends the push without wall impact.
2. **`OnBeforeCommitHP` hook timing & no-op `SceneUpdate.HP` (`actor.go:1977-2016`)**:
   - During `t.rebirth != nil`, Python `deadpool_actions.py:85-86` returns `[]` for `hp < self.hp` without emitting a `SceneUpdate.HP` packet, whereas Go `TankActor.CommitHP` still appends a `SceneUpdate.HP` event with unchanged `self.HP`.
   - During rebirth trigger, `OnBeforeCommitHP` runs before `CommitHP` updates `t.HP = 1` and emits `1605`/`SceneUpdate.HP`, reversing intra-tick packet ordering relative to `344103`/`344104`/`SyncSpeed`.
3. **Extra `S1572` emitted by `TankActor.executeCast` on E follow-up recast (`actor.go:3543`)**:
   Python `deadpool_actions.py:325` returns `self.remove_buff(344212, now) + [scene(...)]` on follow-up recast (emitting only `S1579` for `id == 1` or `S1572` for `id != 1`). Go `executeCast` unconditionally emits `CooldownPacket` (`S1572`) after `Cast` returns `true` with packets, producing an extra `S1572` after `RemoveBuff(344212)` already emitted `S1579`/`S1572`.
4. **Quan Vu `quanvu_hint` missing Deadpool check (`server-go/internal/domain/tanks/quanvu.go`)**:
   Python `server/domain/battle/quanvu_hint.py:25-26` checks `tank == 10000070` (`target.rebirth or target.has_buff(344101, now)`); `quanvu.go` does not have this check.

---

## 5. Known Python Bugs (ADR-0005)

- **On real death (when `344101` is not active), buffs `344111`, `344112`, `344113` are wiped**: Python `TankActions.commit_hp` deletes all `active_buffs` on death (`before > 0 and self.hp == 0`), matching the Chinese `344111` desc ("重生返回战场消失") rather than the Vietnamese `344101` desc ("vĩnh viễn" if interpreted as surviving death). Ported faithfully via `TankActor.handleDeath`.
- **`344111` respawn-time reduction (`nTypeParam=13`) is unused**: Python `TankActions.commit_hp` does not read `nTypeParam=13` or reduce the 2000ms/5000ms respawn delay by `344111` stacks. Ported faithfully.
- **Rebirth restores `was_immune` / `was_untargetable` on `self.info` (`deadpool_actions.py:70-73, 193-194`)**: Go uses `DeadpoolBehavior.DamageImmune` / `IsUntargetable` returning `t.rebirth != nil`, avoiding clobbering unrelated `info` flags.

---

## 6. Skill Description vs Python Discrepancies

1. **Skill `344101` vs Buffs `344111`/`344112`/`344113` (15% vs 10% per stack, respawn speed, permanence)**:
   - Skill `344101` XML `szDesc` states each successful rebirth permanently grants **+15% Physical Attack** and **-15% damage taken**, max 3 stacks.
   - Buff `344111` XML `szBuffDesc` states **+10% Physical Attack**, **-10% damage taken**, and **-10% respawn delay** (lost on respawn), and XML `344112`/`344113` have `fEffectValA = 0.1`/`-0.1`, `iStackAdd = 0.1`/`-0.1`.
   - Python implements **+15% Physical Attack per stack** (`+10%` XML `344112` + `+5% * stacks` in `DeadpoolActions.attr_bonus`) and **-15% damage taken per stack** (`0.15 * stacks` in `tank_actions.damage` for `344113`), ignores the `-10%` respawn-delay reduction on `344111`, and clears all three buffs on actual death.
2. **Buff `344109` duration (2s text vs 4s `iPersistTime`)**:
   - `BuffTemplate_table.xml` `344109` `szBuffDesc` says `持续2秒`, while `iPersistTime` is `4000` (4 seconds). Python uses `iPersistTime=4000`.
3. **Buff `344206` duration (3s text vs 2s `iPersistTime`)**:
   - `BuffTemplate_table.xml` `344206` `szBuffDesc` says `3秒无视碰撞`, while `iPersistTime` is `2000` (2 seconds, matching skill `344201`/`344202` `szDesc`). Python uses `iPersistTime=2000`.
4. **Effect `344203` upper cap (`iEffectUpperType=2, fEffectUpperRate=0.3`)**:
   - `EffectTemplate_table.xml` `344203` includes `iEffectUpperType=2, fEffectUpperRate=0.3`, whereas skill `344201`/`344202` `szDesc` says `对目标造成已失去生命的25%的真实伤害` with no cap. Python (`deadpool_actions.py:230`) uses `(target.max_hp - target.hp) * D('.25')` without capping.
5. **Effect `344304` vs `344306` (2.32 vs 2.5 collision multiplier)**:
   - `BuffTemplate_table.xml` `344303` references `fEffectValB=344304` (`fAddVal=2.32`) and `fEffectValA=344306` (`fAddVal=2.5`), whereas skill `344301` `szDesc` specifies **250%** for both tank-to-tank collision and wall collision. Python (`deadpool_actions.py:272, 292`) uses `D('2.5')` for both.
6. **Skill `344201` projectile width (`iWidth=48`)**:
   - `SkillTemplate_table.xml` `344201` lists `iWidth=48`, whereas Python `shoot()` uses standard `TANK_CONTACT_RADIUS = 36` in `actor_contact`.
