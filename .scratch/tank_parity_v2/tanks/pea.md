# Tank Parity Review: pea (10000033 / PeaActions)

- **Python oracle**: `server/domain/actions/pea_actions.py`
- **Go implementation**: `server-go/internal/domain/tanks/pea.go`
- **Go parity test**: `server-go/internal/domain/tanks/pea_parity_test.go`
- **Cross-file references inspected**: `server/domain/battle/tank_actions.py`, `server/domain/battle/battle_runtime.py`, `server/domain/battle/borrowed_e.py`, `server/domain/actions/medusa_actions.py`, `server/domain/actions/timegoddess_actions.py`, `server/domain/actions/doraemon_actions.py`, `server/domain/actions/falcon_actions.py`, `server-go/internal/domain/arena/actor.go`, `server-go/internal/domain/arena/arena.go`, `server-go/internal/domain/arena/packets.go`, `server-go/internal/domain/tanks/factory.go`, `server-go/internal/domain/tanks/falcon.go`, `server-go/internal/domain/tanks/medusa.go`, `server-go/internal/domain/bots/controller.go`

## 1. Function Parity Table

| Python (`PeaActions`) | Go (`PeaBehavior`) | Status | Notes |
|---|---|---|---|
| `__init__` | `newPeaBehavior` | match | Initializes `eCount=2`, empty `traps`/`bombs`, `gatling=false`, `photosynth=false`, `photoEpoch=0`. |
| `_cooldown(slot, changed)` | `emitCD` / `CooldownPacket` | diff | `emitCD` suppressed all packets whenever `a.ActiveCaster == self`, dropping `Update` E-charge/auto-exit CDs (`CurrentSlot == -1`) and Gatling enter/exit slot-0/slot-2 swap CDs inside `Cast`. |
| `fire_rate_packet()` | `EncodeAttrSync(..., 4, FireIntervalMS)` | match | Emitted in `OnSpawn`, `endGatling`, and `Cast` (slot 2). |
| `_resource(delta, now)` | `addMP` | diff | Go checked `self.InStasis(nowMS)` instead of `self.NoelBoxID != 0` (`noel_box` only in Python). |
| `_activity(now)` | `resetPhoto` / `resetPhotoAt` | diff | See `handle` / `HandleInput` & `Update` below. |
| `on_spawn(now)` | `OnSpawn` | diff | `p.lastMotionBeginMS.Set(0)` breaks if `nowMS == 0`; `Clear()` is cleaner. |
| `_end_gatling(now)` | `endGatling` | diff | Affected by `emitCD` suppressing `ActiveCaster == self` packets during `Cast` (slot 2 exit, slot 0 MP=0 auto-exit) and `Update` (`CurrentSlot == -1`). |
| `interrupt(now)` | `Interrupt` | match | Resets photosynthesis; on death ends Gatling, expires traps, removes `307401` on matching bomb carriers, clears maps/orders. |
| `on_death()` | `OnDeath` | match | Clears `gatling`, `photosynth`, `untargetable`, increments `photoEpoch`. |
| `on_target_death(target, now)` | `OnTargetDeath` | match | Deletes bombs whose `targetID == victim.ID`. |
| `_detonate_bomb(bomb, carrier, now)` | `Cast` case 10 queued callback | match | Snapshots `ActorsInOrder()`, deals `2.78 * power` energy damage with `0.5` lifesteal, grants `+25` MP per enemy with `HPLoss > 0`, applies `307403` to carrier. |
| `update(now)` | `Update` | diff | `emitCD` in `eNextCharge` and `endGatling` was suppressed because `arena.Step` sets `a.ActiveCaster = actor`; also `Motion.Kind == 0` guard missing for non-walk motion. |
| `damage(...)` | `DamageBonus` | match | Returns `1 + 0.05 * stacks` for basic attacks when target has `307121` sourced by `self.ID`. |
| `on_bullet_hit(flight, target, now)` | `OnBulletHit` | match | Checks `self.Alive` and `SourceGeneration`, grants `+5` MP, applies `307121` and `307122`. |
| `_flight(flight, now)` | `ShootOptions.ThroughWalls` | match | Sets `ThroughWalls = true` for `307321` in `Cast` slot 0. |
| `_trap_object(template, pos)` | `AddObjectWithType` / `AddFriendlyObjectWithType` | match | `307201` visible to all, `307211` friendly-only. |
| `clear_hidden_traps(center, radius)` | `ClearHiddenTraps` | match | Removes armed traps within `radius` as expired bullets without triggering damage (called by Falcon radar). |
| `_event(now, kind, data)` | `queueMPRegen`, `resetPhoto`, `queuePhotoTick`, `checkTrap`, bomb/arm closures | match | Same generation/epoch/token checks, intervals (`2500`, `500`, `1000`, `45000`, `20`), `1.57 * power` energy damage with `0.5` lifesteal, `+25` MP, `307231` (1500ms) and `307232`. |
| `handle(message, payload)` | `HandleInput` | diff | `HandleInput` ran before `t.Motion` was set, ignored water/wall-blocked steps (`inWater` / `WalkEnd != dest`), queued `photo_begin` at `nowMS + 2500` instead of `nowMS + duration + 2500`, and left `lastMotionBeginMS` unset so `Update` re-reset photosynthesis on the next tick. |
| `cast(slot, start, dest, target_id, now)` | `Cast` | diff | Trailing `emitCD` / Gatling swap `emitCD` suppressed by `ActiveCaster == self` bug; otherwise all guards, stats, ranges, CDs, and effects match. |

## 2. Go-vs-Python Findings

### High
1. **`emitCD` drops `S1572`/`S1579` packets whenever `a.ActiveCaster == self` (`pea.go:92-95`)**:
   - `arena.Step` (`arena.go:926`) sets `a.ActiveCaster = actor` (`a.CurrentSlot = -1`) before calling `actor.Update(a, nowMS)`. As a result, `p.emitCD(a, self, 1, false)` when E recharges in `Update()`, and `p.endGatling(a, self, nowMS)` when `MP == 0` in `Update()`, silently return without emitting `S1572`/`S1579`/`S1560`? (`S1560` emitted, `S1572`/`S1579` dropped).
   - Inside `Cast` (`a.ActiveCaster == self`, `a.CurrentSlot == req.Slot`):
     - Entering Gatling (`slot == 2`): `emitCD` for `(0, true)`, `(0, false)`, `(2, true)`, `(2, false)` are all dropped; only one `S1572` for slot 2 is emitted by `executeCast`.
     - Exiting Gatling (`slot == 2 && p.gatling`): `endGatling`'s 4 `emitCD` calls are all dropped; slot 0 is never switched back to `307100` on the client.
     - Auto-exiting Gatling on `slot == 0` when MP hits `0`: `endGatling`'s 4 `emitCD` calls are all dropped; neither slot 0 nor slot 2 is switched back on the client.

2. **`HandleInput` (`MsgCBattleMove`) breaks photosynthesis on blocked moves and mis-schedules `photo_begin` (`pea.go:338-350`)**:
   - Python `handle(501)` checks `self.motion and self.motion[2] == now and self.motion[0] != self.motion[1]` *after* `super().handle(501)`, so blocked steps (`inWater` or `WalkEnd != dest`) do not break photosynthesis, and `stationary = max(now, self.motion[3]) = now + duration` schedules `photo_begin` at `now + duration + 2500`.
   - Go `HandleInput` runs *before* `actor.go` sets `t.Motion`: it did not check `inWater` or `WalkEnd == destInt`, did not include `duration` in `stationary`, and did not update `p.lastMotionBeginMS`, causing `photo_begin` to fire 133ms early if no `Step` ran, or `T + 2500` (late) if `Step(T)` ran after the walk ended.

### Medium
3. **`addMP` checks `InStasis(nowMS)` instead of `NoelBoxID != 0` (`pea.go:148`)**:
   - Python `_resource` only suppresses MP changes under `noel_box` (`NoelBoxID != 0`), not `dora_travel` or `357402`.
4. **`Update` checks `Motion` without `Kind == 0`, and `OnSpawn` uses `Set(0)` for `lastMotionBeginMS` (`pea.go:219, 255`)**:
   - `OnSpawn` should `Clear()` `lastMotionBeginMS` so even `nowMS == 0` works; `Update` should require `self.Motion.Kind == 0` so non-walk motions (pushes/dashes) don't spuriously trigger `_activity`.

### Low
5. None beyond the above.

## 3. Fixes Applied
- Removed `if a.ActiveCaster == self { return }` from `emitCD`; instead:
  - In `Cast`, only call trailing `p.emitCD(a, self, slot, false)` when `a.ActiveCaster != self || a.CurrentSlot != slot` (since `executeCast` emits `CooldownPacket` for `req.Slot` when `Cast` returns `true` and emits packets).
  - In `endGatling`, skip `p.emitCD(a, self, 2, false)` only when `a.ActiveCaster == self && a.CurrentSlot == 2` (when Space recast exits Gatling inside `executeCast`, so `executeCast` emits that single `(2, false)` packet without duplication, while `slot == 0` MP-zero exit and `Update` emit all 4 CD packets matching Python).
- Updated `HandleInput` (`MsgCBattleMove`) to mirror `actor.go`'s `water` / `WalkEnd == destInt` validity check, compute walk `duration`, set `p.lastMotionBeginMS.Set(nowMS)`, and schedule `photo_begin` via `resetPhotoAt(a, self, nowMS, nowMS+duration)`.
- Changed `OnSpawn` to `p.lastMotionBeginMS.Clear()` and `Update` motion check to `(!p.lastMotionBeginMS.Active || self.Motion.Begin.AtMS > p.lastMotionBeginMS.AtMS) && self.Motion.Kind == 0 && self.Motion.Start != self.Motion.Dest`.
- Changed `addMP` stasis check from `self.InStasis(nowMS)` to `self.NoelBoxID != 0`.

## 4. Shared-File Issues (Deferred to Phase 3)
- **`TankActor.AddMP` / external MP drains (`actor.go:701`, `medusa.go:267`, `timegoddess.go`, `doraemon.go`)**: In Python (`medusa_actions.py:139-142`), Medusa draining Pea's MP to 0 calls `target._resource(-amount, now)` and synchronously ends Gatling at the drain event timestamp. In Go, `medusa.go` calls `target.AddMP(a, -amount, false)` directly, which has no `Behavior` hook; `PeaBehavior.Update` ends Gatling on the next `Step`/`Update` tick instead of synchronously during Medusa's attack.

## 5. Known Python Bugs (ADR-0005)
- Casting R (`slot == 10`) on an ally in stasis (`noel_box`) sets `self.cooldowns[10]` before calling `self._buff(307401, ...)`, so R goes on full cooldown even though the bomb buff is rejected (`pea_actions.py:346-348`). Go preserves this exact ordering.
- Entering Gatling (`slot == 2`) in `pea_actions.py:342-344, 354` emits `_cooldown(2)` twice (once inside `for changed in (0, 2):` and once via `return packets + [self._cooldown(slot)]`). Go preserves this exact packet sequence.

## 6. Skill Description vs Python Discrepancies
- **`[307201]` `szDesc2`**: Claims E can accumulate 3 charges ("可积攒3次"), whereas XML `iStackCount="2"` and Python (`e_count = 2`) cap at 2 charges.
- **`[307231]` `BuffTemplate_table.xml`**: `iPersistTime="1000"` (1.0s), whereas `[307201]` `szDesc` says 1.5s root and Python (`pea_actions.py:256`) passes `duration=1500`.
- **`[307301]` `szDesc`**: States Gatling mode deals 75% reduced damage to structures ("giảm 75% sát thương lên kiến trúc") and grants +25% range / +50% bullet speed; Python (`pea_actions.py`, `tank_actions.py`) has no 75% structure damage reduction, and `307321` uses `iFlyRange=720`, `iLifeTime=600`, `speed_multiplier=1`.
- **`[307303]` `BuffTemplate_table.xml`**: `fEffectValA="0.5"` (50% damage reduction), whereas `[307301]` `szDesc` says 25% damage reduction and Python (`tank_actions.py:1053-1054`) uses `D('.25')`.
- **`[307401]` `szDesc`**: States photosynthesis restores 5% HP and 5% MP per second, whereas `307133` `fEffectValA="5"` (`iCoolTime=500`) and Python (`pea_actions.py:211`) restore flat `5` MP per 500ms (`10` MP/sec, 5% of base 200 MP) and `2.5%` MaxHP per 500ms (`5%` MaxHP/sec).
