# Parity Review Report: `luffy` (`tank_id=10000046`, `LuffyActions` / `LuffyBehavior`)

- **Python Oracle**: `server/domain/actions/luffy_actions.py`
- **Go Implementation**: `server-go/internal/domain/tanks/luffy.go`
- **Go Tests**: `server-go/internal/domain/tanks/luffy_parity_test.go`
- **XML Reference**: `TankBaseTemplate_table.xml` (`10000046`), `SkillTemplate_table.xml` (`320100`, `320101`, `320201`, `320301`, `320401`, `320501`), `BuffTemplate_table.xml` (`320101`, `320102`, `320211`, `320311`, `320321`, `320411`)

---

## Function Parity Table

| Python (`LuffyActions`) | Go (`LuffyBehavior`) | Status (Pre-Fix) | Notes |
|---|---|---|---|
| `SLOTS = {0: 320100, 1: 320301, 2: 320201}` | `luffySlots` | `match` | Exact slot-to-skill map. |
| `__init__` (`cooldowns.pop(10)`, `channel`, `passive_ready_at`) | `NewLuffyBehavior` + `OnSpawn` (`Cooldowns.Delete(10)`, `syncCooldownSlots`, `RegisterDeadline`) | `match` | `passiveReadyAt` persists across death/respawn, matching Python. |
| `_cooldown` | `CooldownPacket` / `emitCD` | `match` | Encodes `<IBbQQI` (`S1572`) with `count=-1`, `next_charge=0`, `owner=self.ID`. |
| `on_spawn` | `OnSpawn` | `match` | Applies permanent passive trigger buff `320102`. |
| `commit_hp` | `OnBeforeCommitHP` + `CommitHP` | `diff` | **Bug**: Go applies `320101` inside `OnBeforeCommitHP` *before* `t.HP` is committed and *before* `S1605` / `S1564` HP packets are emitted. |
| `_speed` | `SpeedOverride` | `match` | Returns `(0, true)` while `t.channel != nil`. |
| `blocked` | `Blocked` | `match` | Returns `true` while `t.channel != nil` or `BaseBehavior.Blocked`. |
| `interrupt` | `Interrupt` | `match` | Clears `channel`, emits `S1583` (`320201`), calls `SyncSpeed`. |
| `update` | `Update` | `match` | Interrupts channel if `SkillSealed(a, 2, nowMS)`. |
| `_push` | `pushTarget` | `diff` | **Bugs**: (1) Calls mutating `StopPosition` instead of pure `PeekStopPosition` before `Interrupt`; (2) `emitMoveScene` emits `Direction: 0` instead of `8`. |
| `_event('luffy_push')` | `stepPush` | `diff` | **Bugs**: (1) `emitMoveScene` emits `Direction: 0` instead of `8`; (2) `accept_water_reclip` missing (blocked by shared `TankActor` / `thuytinh.go` gap). |
| `_event('luffy_punch')` | inline queued callback in `Cast` | `diff` | **Bugs**: (1) Uses `coneEnemyTargets` (evaluates `inCone` before loop rather than inside loop over `enemies` snapshot); (2) missing `cur.Generation != ch.generation` guard. |
| `cast` | `Cast` + `HandlesSlot0Cast` | `diff` | **Bugs**: (1) When rooted (`LastSpeed == 0`), not in forced motion, and 0 enemies in cone, Slot 2 emits 0 packets so `executeCast` skips `CooldownPacket`, `clearPKSafe`, and stealth break; (2) Slot 1 & Slot 2 don't snapshot `enemies` / check `inCone` inside loop; (3) `S1572` emitted after instead of before skill/fire/buff packets. |
| — | `IsReady` | `extra-in-go` | Implements `IsChannelingOrReady()` capability (`t.channel != nil`). |
| — | `syncCooldownSlots`, `emitCD` | `extra-in-go` | Go helpers for slot map initialization and `S1572` emission. |

---

## Go-vs-Python Findings

### High
1. **Passive `320101` applied before `CommitHP` / `S1605` / `S1564`**:
   In `luffy.go:88-98`, `OnBeforeCommitHP` calls `applyBuffIDs(a, self, self, nowMS, 320101)` before `TankActor.CommitHP` updates `t.HP` and emits `S1605` (combat text) and `S1564` (scene HP). In `luffy_actions.py:44-46`, `super().commit_hp(max(D(1), hp), now, critical=critical)` runs first and `self._buff(320101, now)` runs after.
2. **Slot 2 (`320201`) fails to emit `S1572` / break stealth / clear `PKSafeUntil` when rooted with 0 cone targets**:
   In `luffy.go:254-256`, `Cast` skips emitting `S1572` when `a.ActiveCaster == self`, relying on `arena.TankActor.executeCast` (`actor.go:3540-3545`). If Luffy is rooted (`LastSpeed == 0`), not in forced motion, and 0 enemies are in the cone, `Cast` emits no packets or scene updates, making `castEmitted == false` in `executeCast`. In `luffy_actions.py:192`, `packets = [self._cooldown(slot)]` is always emitted first, so `cast_packets` is always non-empty.
3. **`pushTarget` mutates `Position` / `Motion` before `Interrupt`**:
   In `luffy.go:131`, `pushTarget` calls `target.StopPosition(a, nowMS, false)`, which unconditionally mutates `target.Position` and sets `target.Motion = nil` before `target.Behavior.Interrupt(a, target, "push", nowMS)` runs, even when `start == cur`. Python (`luffy_actions.py:70-80`) uses pure query `target.stop_position(now)` (`PeekStopPosition`) and only mutates `target.position, target.motion` if `start != current`.

### Medium
4. **`MoveEvent.Direction` is `0` instead of `8` in `pushTarget` and `stepPush`**:
   `luffy.go:168,221` calls `emitMoveScene` (`kit_helpers.go:52`), which leaves `Direction: 0` instead of `8` (`luffy_actions.py:100,165` via `self._move_event(..., owner=target.id)`).
5. **AoE loop re-entrancy / snapshot order in Slot 1, Slot 2, and `luffy_punch`**:
   - Slot 1 (`luffy.go:271`) iterates `a.ActorsInOrder()` live instead of snapshotting `enemies(self, area=True)` before the loop.
   - Slot 2 (`luffy.go:295`) and `luffy_punch` (`luffy.go:307`) call `coneEnemyTargets`, evaluating `inCone(tgt.PositionAt(...), ...)` prior to the loop rather than per-target inside the loop over the `enemies` snapshot.
6. **`stepPush` water-wall reclip (`accept_water_reclip`) missing (shared-file blocked)**:
   `luffy.go:181-184` aborts the push whenever `tgt.Motion != cast.motion` without checking `accept_water_reclip`, because `arena.TankActor` and `thuytinh.go` do not yet record `water_motion_reclip`.

### Low
7. **`luffy_punch` missing `cur.Generation != ch.generation` check and `stepPush` deadline cleanup**:
   Add `cur.Generation != ch.generation` guard in `luffy_punch` and clear `cast.previous` / `cast.end` when `stepPush` terminates. Also check `!t.passiveReadyAt.Active || nowMS >= t.passiveReadyAt.AtMS` explicitly in `OnBeforeCommitHP`.

---

## Fixes Applied

1. **`server-go/internal/domain/tanks/luffy.go`**:
   - **`OnBeforeCommitHP` + `CommitHP`**: Moved `320101` buff application into `CommitHP` (via `pendingPassive` flag) so `t.HP` is committed and `S1605` / `S1564` HP packets are emitted *before* `S1558` (`320101`), matching Python `super().commit_hp(max(D(1), hp), now) + self._buff(320101, now)`. Guarded `!t.passiveReadyAt.Active || nowMS >= t.passiveReadyAt.AtMS`.
   - **`Cast` + `CooldownPacket` (`cdEmittedInCast`)**: Emitted `S1572` inside `Cast` (before skill/fire/buff/speed packets) when `self.Behavior == t`, suppressing the duplicate `executeCast` emit via `cdEmittedInCast` so Slot 2 casts while rooted with 0 cone targets still emit `S1572`, clear `PKSafeUntil`, and break stealth (`510501`/`358902`).
   - **`pushTarget`**: Switched `target.StopPosition(a, nowMS, false)` to pure query `target.PeekStopPosition(a, nowMS)` so `target.Position` and `target.Motion` are only mutated when `intPoint(start) != intPoint(cur)` before `target.Behavior.Interrupt`.
   - **`pushTarget` & `stepPush` `MoveEvent.Direction`**: Emitted `arena.MoveEvent{..., Direction: 8}` directly instead of `emitMoveScene` (`Direction: 0`), and cleared `cast.previous` / `cast.end` when `stepPush` terminates.
   - **AoE loop re-entrancy & generation guard**: Snapshotted `areaEnemyTargets(..., -1, ...)` before the loop in Slot 1, Slot 2, and `luffy_punch`, evaluating `inStrip` / `inCone` per target inside the loop; added `cur.Generation != ch.generation` check in `luffy_punch`.
2. **`server-go/internal/domain/tanks/luffy_parity_test.go`**:
   - Added end-to-end parity tests via `arena.HandleInput` (`C510` / `C503`) + `ShiftAll`:
     - `TestLuffyBehaviorCapabilitiesAndCrystalCDR`
     - `TestLuffyPassiveThresholdRescueCooldownAndPacketOrder`
     - `TestLuffySlot1GiantPistolPushWallAllyEnemyAndOneCollision`
     - `TestLuffySlot2RootedZeroTargetsStealthBreakChannelAndInterrupt`
     - `TestLuffySlot0BasicAttackAndWallImpactPush`

---

## Shared-File Issues (Deferred to Phase 3)

1. **`server-go/internal/domain/arena/actor.go` + `server-go/internal/domain/tanks/thuytinh.go`**:
   Missing `WaterMotionReclip` tracking on `TankActor` (recorded by ThuyTinh when a water wall clips an ongoing `Kind == 1` motion) and `AcceptWaterReclip` helper. Until added in shared files, `LuffyBehavior.stepPush` cannot distinguish a water-wall reclip from an unrelated motion replacement and therefore aborts the push on `tgt.Motion != cast.motion`.
2. **`server-go/internal/domain/tanks/kit_helpers.go`**:
   `emitMoveScene` leaves `MoveEvent.Direction = 0` instead of `8` (worked around locally in `luffy.go` by constructing `arena.MoveEvent{..., Direction: 8}`).
3. **`server-go/internal/domain/arena/actor.go:3540-3550`**:
   `executeCast` gates `CooldownPacket`, `clearPKSafe`, and stealth-breaking on `castEmitted`, which drops cooldown/stealth side-effects if a behavior's `Cast` emits no packets of its own (worked around locally in `luffy.go` by emitting `S1572` inside `Cast` when `self.Behavior == t`).
4. **`server-go/internal/domain/tanks/quanvu.go` / `arena`**:
   Python `quanvu_hint.survives_execute` checks `now >= target.passive_ready_at` for tank `10000046` (Luffy); if QuanVu execute hints are implemented in Go, Luffy's passive readiness needs to be exposed.

---

## Known Python Bugs (ADR-0005)

- **Space (`320201`) root duration overwrite (`luffy_actions.py:112-113, 218`)**: On cast at `T`, `320211` is applied for `1000ms`, then punches 1..4 (at `T+200`..`T+800`) apply `320211` with `duration=200` (`refresh=False`), overwriting the `1000ms` buff so enemies leaving the cone early unroot after `200ms` instead of `1000ms`. Ported faithfully in Go.
- **E (`320301`) enemy-enemy collision damage uses pushed target's MaxHP (`luffy_actions.py:167-171`)**: When pushed enemy `target` collides with another enemy `other`, both `target` and `other` receive `target.max_hp * D('.05')` physical damage (rather than `other.max_hp`). Ported faithfully in Go.

---

## Skill Description vs Python Discrepancies

1. **`TankBaseTemplate_table.xml` (`szOpposeIllustrate`) vs Python/`SkillTemplate_table.xml`/`BuffTemplate_table.xml`**:
   `TankBaseTemplate_table.xml` describes Luffy's passive as immune to *physical* damage (`免疫所有物理伤害`), whereas `SkillTemplate_table.xml` `[320101]` (`免疫所有伤害`), `BuffTemplate_table.xml` `[320101]` (`免疫任何伤害`), and Python `damage_immune` (`tank_actions.py:961`) make `320101` immune to **all** damage schools (physical, energy, and true).
2. **`SkillTemplate_table.xml` `[320101]` lethal-hit clamp**:
   XML only states damage immunity below 40% HP for 3s (30s CD); Python (`luffy_actions.py:44`) also clamps the triggering hit's HP to `max(D(1), hp)` so a lethal hit from `> 0` HP cannot kill Luffy before the 3s immunity begins.
3. **`SkillTemplate_table.xml` `[320301]` collision damage school & MaxHP**:
   XML states colliding with wall/ally/enemy deals `5%` max HP damage without specifying damage school or which tank's max HP is used for the second enemy; Python deals `target.max_hp * 0.05` as `'physical'` damage to both victims.
4. **`SkillTemplate_table.xml` `[320201]` root duration**:
   XML states enemies are rooted during the 1s attack; Python roots for `1000ms` on cast and overwrites with `200ms` on punches 1..4.
