# Tank Parity Review: `chudu` (`10000112`, `ChuDuActions`)

- **Python oracle**: `server/domain/actions/chudu_actions.py`
- **Go implementation**: `server-go/internal/domain/tanks/chudu.go`
- **Go parity tests**: `server-go/internal/domain/tanks/chudu_parity_test.go`
- **Cross-file references checked**: `server/domain/battle/tank_actions.py`, `server/domain/battle/battle_runtime.py`, `server/domain/battle/crystal_combat.py`, `server/domain/battle/borrowed_e.py`, `server/domain/battle/borrowed_e_rules.py`, `server/domain/bots/bot_ai.py`, `server/domain/bots/bot_ai07.py`, `server-go/internal/domain/arena/actor.go`, `server-go/internal/domain/arena/arena.go`, `server-go/internal/domain/tanks/kakashi.go`, `server-go/internal/domain/tanks/borrowed_e_rules.go`, `data/xmlpack/SkillTemplate_table.xml`, `data/xmlpack/BuffTemplate_table.xml`.

---

## Function Parity Table

| Python (`ChuDuActions`) | Go (`ChuDuBehavior`) | Status | Notes |
|---|---|---|---|
| `__init__` | `newChuDuBehavior` | `match` | Initializes `eCount=3`, `marks`, `orbs`, `rewarded`. |
| `_cooldown` | `emitCD` / `CooldownPacket` | `match` | Overrides slot 10 to `388431`/end=0 while channeling; slot 1 uses `eCount` and `eNextCharge`. |
| `_resource` | `addMP` / `AddResource` | `diff` -> `fixed` | Missing `arena.ResourceProvider` (`AddResource`) for external MP grants/drains (e.g., Doraemon). |
| `on_spawn` | `OnSpawn` | `diff` -> `fixed` | Added `borrowed` guard for Kakashi borrowed E isolation. |
| `_speed` | `Speed` | `match` | Returns `0` during `ready`, else `base`. |
| `blocked` | `Blocked` | `match` | Returns `true` during `ready`. |
| `cc_immune` | `CCImmune` | `match` | Returns `true` during `channel` (including `slow=true`). |
| `(channel attr)` | `IsChanneling` | `missing-in-go` -> `fixed` | Critical for `actor.go` `silenceChuChannel` (`CCImmune` bypass for external silences during R) and bots. |
| `(borrowed mode)` | `SetBorrowedMode` | `missing-in-go` -> `fixed` | Required by `kakashi.go` / `borrowed_e_rules.go` to disable `_burn` and `_reward`. |
| `update` | `Update` | `match` | Seals ready, ends channel on external silence, ticks E charge regeneration with `SkillCooldown(..., 8000, -1)`. |
| `_silenced` | `silenced` | `match` | Checks external non-self buff with `nEffectType in (35, 66)` and `fEffectValB == 0 || (fEffectValB&8) != 0`. |
| `_end_channel` | `endChannel` | `match` | Clears `channel`, sets slot 10 CD (`6000`), removes `CHANNEL_BUFFS`, applies `388435`, emits CDs, syncs speed. |
| `interrupt` | `Interrupt` | `match` | Clears `ready` (sets slot 10 CD if slot 10), emits `S1583` + CD, calls `endChannel`, syncs speed. |
| `handle` (`514`) | `HandleInput` (`MsgCBattleAim`) | `diff` -> `fixed` | Compare against exact `PositionAt(nowMS)` float point rather than rounded `intPoint`. |
| `_enemies` | `areaEnemyTargets` | `match` | Deterministic `ActorsInOrder()`, `Alive`, `Camp != self.Camp`, `IsAreaTargetable`, `Dist <= radius`. |
| `_valid` | `validMark` | `match` | Checks pointer identity, `Alive`, `Generation`, `BuffVersion(388113)`, `end`, `HasBuff(388113)`. |
| `_burn` | `burn` | `diff` -> `fixed` | Added `borrowed` guard, `SourceID`/`Harmful` in `RejectBuff`, and `HasBuff` guard before removing `388115..388119`. |
| `_reward` | `reward` | `diff` -> `fixed` | Added `borrowed` guard and `syncESlot` after reducing `eNextCharge`. |
| `on_target_death` | `OnTargetDeath` | `match` | Pops mark, checks target gen, `now <= end`, `BuffVersion(388113)`, calls `reward`. |
| `_hurt` | `hurt` | `match` | Energy school, `SourceGeneration`, `lifesteal`, death reward, `lost && burn` trigger. |
| `on_bullet_hit` | `OnBulletHit` | `match` | Removes `388141` if `SourceGeneration == Generation`; calls `reward` if target died. |
| `_new_orb` | `spawnOrb` | `match` | Spawns type-5 `388201` + `388206` prop, schedules 8s `explodeOrb`. |
| `_ignite` | (inline in `Cast`/`queueBeam`) | `match` | Space calls `explodeOrb` immediately; R sets `ignited=true` and queues 1000ms `explodeOrb`. |
| `_explode_orb` | `explodeOrb` | `diff` -> `fixed` | Added `syncESlot` after 25% `eNextCharge` reduction. |
| `_in_cone` | `chuDuInCone` | `match` | `dist == 0 -> true`, `dist <= 456`, `length > 0`, `cos(7.5 deg)`. |
| `_flight` | `HandleFlight` | `diff` -> `fixed` | Fixed E knockback `SetMotion` dir `8` + single `MoveEvent` at `Motion.Dest` with `Direction: 8`. |
| `_event` | queued callbacks (`queueRegen`, `queueDot`, `queueGround`, `queueBeam`, `queueCost`, etc.) | `match` | All timers use `a.Queue` and `arena.Deadline` (`ShiftAll`-safe). |
| `cast` | `Cast` | `match` | Slot 10 cancel, guards, slot 0 energy basic, slot 1 E charge/shot, slot 2/10 ready windup. |

---

## Go-vs-Python Findings

### High
1. **Missing `IsChanneling() bool` on `ChuDuBehavior`**:
   - `actor.go:1511-1518` relies on `t.Behavior.(interface{ IsChanneling() bool })` for `silenceChuChannel` to allow external silences (`nEffectType` 35/66 with `fEffectValB == 0 || fEffectValB&8 != 0`) to bypass `CCImmune` during R channel (`388402`).
   - `actor.go:215` (`IsChannelingOrReady()`) and bot controllers also query `IsChanneling()`.
   - Without `IsChanneling()`, external silences were blocked by `CCImmune` instead of interrupting ChuDu's R channel.
2. **Missing `SetBorrowedMode(bool)` (`arena.BorrowableBehavior`) on `ChuDuBehavior`**:
   - `borrowed_e_rules.go:76` specifies `DisabledPassives: ["_burn", "_reward"]` for donor `10000112`, and `kakashi.go:830-832` invokes `SetBorrowedMode(true)`.
   - Without it, Kakashi borrowing ChuDu's E applied ChuDu's passive burn (`388111..388119`) and kill/assist rewards (`+15 MP`, `388121`, CD reductions).

### Medium
3. **Duplicate & wrong `MoveEvent` on E self-knockback (`HandleFlight`, `chudu.go:539-543`)**:
   - Python calls `_set_motion` (no packet) + `_move_event(self.motion[1], 720, 1)` (1 event at destination with `direction=8`).
   - Go passed `dir=0` to `SetMotion` (which emits a `MoveEvent` at `start`) and then called `emitMoveScene` at `Motion.Dest` with `Direction=0`.
4. **Missing `arena.ResourceProvider` (`AddResource`)**:
   - Python checks `hasattr(target, '_resource')` (e.g. Doraemon heal `+30` MP). Go checks `arena.ResourceProvider`, which `ChuDuBehavior` did not implement.
5. **Missing `SourceID` / `Harmful` in `burn`'s `RejectBuff` pre-check (`chudu.go:296`)**:
   - `RejectBuff` was called with `arena.BuffSpec{EffectType: 201}` (`SourceID == 0`), causing target behaviors that inspect `a.Actor(spec.SourceID)` (e.g. Hades vanish, Edwina ready) to return `false` and create orphaned marks/DoT timers even though `388113` was subsequently rejected.

### Low
6. **`reward` and `explodeOrb` did not call `syncESlot`**:
   - Leaving `Cooldowns[1].NextCharge` stale until the next `Update`.
7. **`burn` called `RemoveBuffByTemplate` for `388115..388119` unconditionally**:
   - Python checks `if target.has_buff(template, now)` first, avoiding redundant `BuffVersions` increments and `SyncSpeed` calls.
8. **`HandleInput` (`MsgCBattleAim`) rounded `PositionAt(nowMS)` before equality check**:
   - Python compares `(x, y) != self.position_at(now)` directly.

---

## Fixes Applied
- Added `borrowed bool`, `IsChanneling() bool`, `SetBorrowedMode(bool)`, and `AddResource(...)` to `ChuDuBehavior`.
- Guarded `OnSpawn`, `syncESlot`, `syncCooldownSlots`, `emitCD`, `burn`, `reward`, and `Cast` E-charge mutation when `c.borrowed` is true.
- Fixed E knockback in `HandleFlight` to pass `dir=8` to `SetMotion` and emit one `MoveEvent` at `Motion.Dest` with `Direction: 8`.
- Passed `SourceID: self.ID` and `Harmful: target.Camp != self.Camp` in `burn`'s `RejectBuff` check, and guarded `388115..388119` removal with `target.HasBuff`.
- Added `c.syncESlot` calls in `reward` and `explodeOrb`.
- Updated `HandleInput` aim check to compare exact `PositionAt(nowMS)` floats.

---

## Shared-File Issues (Deferred to Phase 3)
1. **`server-go/internal/domain/arena/arena.go` (`TeamVisible`, lines 508-538)**:
   - Missing Python `bot_ai.py::observable` checks: non-turret/barrier `map_object` exclusion, `turret_locked()`, `target.IsUntargetable`, Map 40 `600px` cap, and `maya_map.visible_from` (MapID 1, 40). Affects ChuDu Space (`388301`) target selection.
2. **`server-go/internal/domain/tanks/kakashi.go` (`endDonorRun` for queued donor callbacks)**:
   - Delayed donor callbacks such as ChuDu's `explodeOrb` (`+8000ms`) are not wrapped with `beginDonorRun`/`endDonorRun`, so `HasScaledERefund: true` for `10000112` does not refund Kakashi's E cooldown on orb detonation.
3. **`server-go/internal/domain/arena/actor.go` (`executeCast`, lines 3543-3545)**:
   - Manual R channel cancel via `Cast(slot=10)` emits `S1579 + S1572` inside `endChannel`, and `executeCast` emits an extra `S1572` for slot 10 because `castEmitted` is true.

---

## Known Python Bugs (ADR-0005)
1. `chudu_actions.py:_burn` overrides XML `iPersistTime=3000` on `388111..388113, 388115..388119` to `2000ms`, deals missing-HP energy DoT `(max_hp - hp) * 0.025` at `T+1000` and `T+2000` (`final=True` uses `now <= mark['end']`), and applies to all enemy targets. Ported faithfully.
2. `chudu_actions.py:_explode_orb` reduces `e_next_charge` by 25% only when `e_next_charge` is active (not the 2s inter-charge `cooldowns[1]`), and `chu_ground` ticks at `1s, 2s, 3s` (re-triggering `_burn`) rather than `0s, 1s, 2s`. Ported faithfully.
3. `chudu_actions.py:on_bullet_hit` clears Space seal `388141` on any basic bullet contact regardless of whether HP damage was dealt. Ported faithfully.

---

## Skill Description vs Python Discrepancies
1. **`[388100]` Basic attack (`朱雀羽扇`)**: XML `nProperty=1` (physical) and `szDesc` says basic attribute damage; Python uses `iEgAtk` and `school='energy'`.
2. **`[388101]` vs `[388401]` Passive (`东风浩荡` / `炼狱之息`)**:
   - `[388401]` `szDesc` says 3s burn duration, 2.5% *current* HP DoT, players-only DoT, 5% CD reduction and +25 MP on kill/assist.
   - `[388101]` `szDesc` says 2s burn duration, 2.5% *missing* HP DoT, +15 MP on kill/assist.
   - `BuffTemplate_table.xml` (`388111..388119`, `388113`) has `iPersistTime=3000` and `388113` says current HP 2.5%.
   - Python implements `[388101]` (`2000ms` duration, `2.5%` missing HP DoT on any enemy, `+15` MP on kill/assist, and flat 5% of base CD: `400ms` E / `1500ms` Space / `300ms` R).
3. **`[388201]` E (`湮灭炎弹`)**: XML `iSelectRange=96`, whereas Python uses radius `168` for blast, self-knockback, orb explosion, and ground pool; XML mentions 25 MP on damage, which Python grants in 5 ticks of 5 MP (`400ms..2000ms`).
4. **`[388301]` Space (`烽火燎原`)**: XML says Space seal is removed when basic attack *deals damage*; Python `on_bullet_hit` removes `388141` on any basic bullet hit even if 0 damage.
5. **`[388401]` R (`炼狱之息`)**: XML says 25 MP/s and 125% energy/s (+50% at tip); Python implements 10 MP per `400ms` (`388421` `iMpCost=10`, `388404` `iCoolTime=400`) and `37.5%` (`56.25%` beyond `408px`) per `300ms` (`388403` `iCoolTime=300`).
