# Tank Parity Report: Pegasus (`10000035` / `PegasusActions`)

- **Python Oracle**: `server/domain/actions/pegasus_actions.py` (`PegasusActions`)
- **Go Implementation**: `server-go/internal/domain/tanks/pegasus.go` (`PegasusBehavior`)
- **Go Parity Tests**: `server-go/internal/domain/tanks/pegasus_parity_test.go`

## 1. Function Parity Table

| Python (`PegasusActions`) | Go (`PegasusBehavior`) | Status | Notes |
|---|---|---|---|
| `__init__` | `NewPegasusBehavior` / `PegasusBehavior` | diff | `shieldBlocked` used `map[string]bool` (`opts.Tag`); `assists` stored raw `int64` without `generation` or `ShiftDeadlines` |
| `_cooldown` | `CooldownPacket`, `emitCD` | diff | `emitCD` returned early when `a.ActiveCaster == self`, suppressing R charge-refill `S1572` inside `Arena.Step` -> `Update` |
| `_ward` | `ward` | diff | Not disabled when `t.borrowed == true` (`borrowed_e_rules.py` disables `_ward`); lacked `removingWard` guard on manual removal at expiry tick |
| `remove_buff` | `RemoveBuff` | diff | Relied on `nowMS >= buff.End.AtMS` without guarding manual removal in `ward` / `BlockHit` |
| `on_spawn` | `OnSpawn` | match | Clears state, syncs R charges, applies `309101..309105`, grants passive ward `309111`, emits `S1579`/`S1572` for slot 1 |
| `_engage` | `engage` | match | Registers `pegasusCombat.end` deadline (`now + 5000`), queues `pegasus_idle` callback |
| `on_combat` | `OnCombat`, `OnDamageDealt` | diff | Shared `actor.go` never invokes `OnCombat`; `OnDamageDealt` refreshes `engage` when `PotentialDamage > 0` |
| `block_hit` | `BlockHit` | diff | Used dead `opts.Tag` instead of `CurrentFlight` / `DamageContextID` attack identity; missed `opts.ResolvedDamage != nil` guard |
| `damage` | `OnDamageDealt` | match | Checks `HasSourceGen`/`SourceGeneration == self.Generation`, `self.Alive`, and `out.Killed` -> `ward(false)` |
| `reject_buff` | `RejectBuff` | match | Rejects enemy buffs while `t.vanish != nil` |
| `cc_immune` | `CCImmune` | match | Returns `true` (including slows) while `t.vanish != nil` |
| `_speed` | `SpeedOverride` | match | Returns `0, true` when `t.ready != nil` |
| `blocked` | `Blocked` | match | Returns `true` when `t.ready != nil`, else `BaseBehavior.Blocked` |
| `(info['untargetable'])` | `IsUntargetable` | match | Returns `t.vanish != nil` (`IsAreaTargetable` also false via `actor.go`) |
| `(info['damage_immune'])` | `DamageImmune` | match | Returns `t.vanish != nil` |
| `_appear` | `appear` | diff | Should suppress slot 1 CD packet emission when `t.borrowed == true` |
| `interrupt` | `Interrupt` | match | Clears `t.ready` + emits `S1583` (`309301`); if `!self.Alive`, calls `appear(dead=true)`; calls `SyncSpeed` |
| `update` | `Update` | diff | `emitCD` suppressed R refill `S1572`; never pruned `t.shieldBlocked` against active projectiles |
| `on_target_death` | `OnTargetDeath` | diff | `assists` did not store/verify `generation`; missing `ShiftDeadlines` for `assists` |
| `_event` (`pegasus_idle`, `pegasus_appear`, `pegasus_impact`, `pegasus_meteors`) | Closures in `engage`, `Cast`, `appear` | match | `pegasus_impact` filters `Alive && Camp != cur.Camp && Dist <= 144`; `pegasus_meteors` fires 12 piercing shots at `30°` increments |
| `_flight` | `HandleFlight` | diff | `HandleFlight` did not pass `BulletID: proj.ID` in `DamageOptions`; `piercingStep` sorts contacts vs insertion order |
| `cast` | `Cast`, `HandlesSlot0Cast` | diff | Slot 1 `ward` and slot 1 `emitCooldownSlot` ran even in `borrowed` mode |
| (extra in Go) | `Init` | extra-in-go | Registers `&t.rNextCharge` deadline |
| (extra in Go) | `ShiftDeadlines` | extra-in-go | Required for `Arena.ShiftAll` to shift `assists` and `shieldBlocked` volley `beginMS` |
| (extra in Go) | `SetBorrowedMode` | extra-in-go | Implements `arena.BorrowableBehavior` to disable `_ward` for Kakashi donor isolation |
| (extra in Go) | `IsReady` | extra-in-go | Exposes `t.ready != nil` |

## 2. Go-vs-Python Findings (by Severity)

### High
1. **`emitCD` suppressed R charge-refill `S1572` inside `Arena.Step` -> `Update`** (`pegasus.go:114-117, 309`):
   - `Arena.Step` (`arena.go:925-928`) sets `a.ActiveCaster = actor` with `a.CurrentSlot = -1` and `a.DamageContextID = 0` before calling `actor.Update(a, nowMS)`.
   - `PegasusBehavior.emitCD` checked `if a.ActiveCaster == self { return }`, silently dropping `S1572` whenever R (`slot 10`) refilled a charge in `Update`.
2. **`BlockHit` used dead `opts.Tag` for `shieldBlocked` deduplication and never pruned `shieldBlocked`** (`pegasus.go:37, 202-209, 295`):
   - `opts.Tag` is never populated by `TankActor.Damage` or `FlightStep`, so `t.shieldBlocked[opts.Tag]` was dead code and simultaneous pellets / single-cast multi-hits drained multiple ward charges instead of 1 per attack key.
   - `Update` never pruned `t.shieldBlocked` against live `a.ActiveProjectiles()` (Python `pegasus_actions.py:154-159`), and `BlockHit` did not ignore `opts.ResolvedDamage != nil` (Python `tank_actions.py:1233`).
3. **Missing `ShiftDeadlines` for `t.assists` and `shieldBlocked` volley timestamps** (`pegasus.go:40`):
   - `t.assists` stored raw `int64` expiry timestamps (`nowMS + 5000`) without implementing `arena.DeadlineShifter`, causing Space assist CD-reset windows to expire prematurely after `Arena.ShiftAll(deltaMS)`.

### Medium
4. **`RemoveBuff` false expiry re-ward when `309131` is manually removed on its expiry tick** (`pegasus.go:133-147, 211`):
   - Because `TankBehavior.RemoveBuff` lacks an `expired bool` parameter, `pegasus.go` inferred expiry from `nowMS >= buff.End.AtMS`. Calling `removeBuffIDs` inside `ward` or `BlockHit` at the exact expiry millisecond while `t.combat == nil` could falsely trigger expiry re-ward (`309111`).
5. **`assists` did not store/check caster `Generation`** (`pegasus.go:40, 313-326, 349-351`):
   - Python checks `mark['generation'] != self.generation` in `on_target_death`. Storing `pegasusAssist{endMS, generation}` makes this explicit even outside respawn clears.
6. **Missing `BorrowableBehavior` (`SetBorrowedMode`) for Kakashi donor `_ward` rule** (`borrowed_e_rules.go:43`, `pegasus.go:402, 276`):
   - Python `borrowed_e_rules.py:223` disables `_ward` when Kakashi borrows Pegasus E (`10000035`), whereas `pegasus.go` unconditionally applied `309131` and emitted slot 1 CD packets.

### Low
7. **`HandleFlight` omitted `BulletID: proj.ID` in `DamageOptions`** (`pegasus.go:354-359`):
   - Passing `BulletID: proj.ID` aligns projectile damage attribution with sibling tanks.

## 3. Fixes Applied

1. Updated `emitCD` to suppress emission only when `a.ActiveCaster == self && a.CurrentSlot == slot && a.DamageContextID != 0` (active `executeCast` for that exact slot), and emitted `t.emitCD(a, self, 10)` for each refilled charge in `Update`.
2. Replaced `map[string]bool` with `map[pegasusBlockKey]struct{}` in `BlockHit` / `Update`:
   - Guards `opts.ResolvedDamage != nil` and `amount.Sign() <= 0`.
   - Keys non-reflected in-flight simultaneous volleys (`!Proc && !Reflected && SkillTemplate != 309301 && (opts.BulletID == 0 || opts.BulletID == f.ID)`) by `(OwnerID, SourceGeneration, SkillTemplate, Begin.AtMS)`; keys Pegasus meteors (`309301`), procs, reflected flights, or distinct `BulletID`s by `(OwnerID, BulletID)`; keys synchronous multi-hit casts by `(source.ID, DamageContextID)`; and preserves explicit `opts.Tag`.
   - Prunes `t.shieldBlocked` in `Update` against `a.ActiveProjectiles()` (matching Python's `shield_blocked.intersection_update(live)`).
3. Implemented `ShiftDeadlines(deltaMS int64)` on `*PegasusBehavior` to shift `t.assists` deadlines (clamped against `math.MaxInt64` overflow) and `pegasusBlockVolley` `beginMS` keys without double-shifting registered `arena.Deadline`s (`rNextCharge`, `vanish.begin`, `combat.end`).
4. Added `removingWard bool` guard around `removeBuffIDs` in `ward` and `BlockHit` so manual removals on the exact expiry tick cannot trigger `RemoveBuff`'s expiry re-ward.
5. Changed `t.assists` to `map[arena.ActorGenKey]pegasusAssist` storing `{endMS, generation}` and verified `mark.generation == self.Generation` in `OnTargetDeath`.
6. Implemented `SetBorrowedMode(borrowed bool)` (`arena.BorrowableBehavior`) to disable `t.ward(...)` and slot 1 CD packet emissions when running as a Kakashi donor.
7. Passed `BulletID: proj.ID` in `HandleFlight` `DamageOptions`.
8. Expanded `server-go/internal/domain/tanks/pegasus_parity_test.go` with full lifecycle E2E tests via `arena.HandleInput` and `Arena.ShiftAll`.

## 4. Shared-File Issues (Deferred to Phase 3)

- `server-go/internal/domain/arena/actor.go` (`TankActor.Damage`): does not invoke `Behavior.OnCombat(a, t, nowMS)` when `amount > 0` prior to `target.Behavior.BlockHit` / `PreventLethalHit` (Python `tank_actions.py:1231-1232`). Consequently, if Pegasus attacks an enemy whose `BlockHit` (e.g., another Pegasus's ward or Nightwing dodge) or `PreventLethalHit` intercepts the hit, `OnDamageDealt` is not called and Pegasus's 5s combat timer (`engage`) is not refreshed.
- `server-go/internal/domain/arena/actor.go` (`TankBehavior.RemoveBuff`): lacks an `expired bool` parameter, so behaviors must infer expiry from `nowMS >= buff.End.AtMS` (an external cleanse on the exact expiry millisecond could still be misclassified).
- `server-go/internal/domain/arena/actor.go` (`TankActor.Damage`): calls `target.Behavior.BlockHit` even when `opts.ResolvedDamage != nil` (Python `tank_actions.py:1233` skips `block_hit` when `resolved_damage is not None`). Mitigated locally inside `PegasusBehavior.BlockHit`.
- `server-go/internal/domain/tanks/factory.go` (`piercingStep`): sorts contacts by `(frac, target.ID)` and checks `hit < wallFrac` against `dueMS`, whereas Python `pegasus_actions.py:_flight` iterates `actors.values()` in insertion order without sorting and `_water_blocked_flight` clamps `due` to `wall_due`.

## 5. Known Python Bugs (ADR-0005)

- `pegasus_actions.py:191-196` (`pegasus_impact`): checks `target.alive and target.camp != self.camp and math.dist(...) <= 144` without checking `target.is_area_targetable()`, so stealthed/untargetable enemies within 144px are still damaged and stunned by E2 landing. Preserved in Go.
- `pegasus_actions.py:136-143` (`interrupt`): only calls `_appear(now, dead=True)` when `not self.alive`; external CC/displacement while alive does not end `self.vanish` (normally unreachable due to `cc_immune`/`reject_buff`). Preserved in Go.

## 6. Skill Description vs Python Discrepancies

- **Basic Attack (`309100` 音速拳) damage school**: XML `SkillTemplate[309100]` `szDesc` says `伤害类型：无` (`基础属性伤害`), whereas Python (`pegasus_actions.py:300`) deals `'energy'` school damage scaling with `iEgAtk`. Go matches Python.
- **Skill-granted shield hits (`309131` 女神意志)**: XML `BuffTemplate[309131]` has `iUseNum=2` and `szBuffDesc='吸收2次直接伤害'` (2 hits), whereas `fEffectValA=3`, `SkillTemplate[309101]`/`[309401]` `szDesc`, and Python (`pegasus_actions.py:38`) grant `ward_count = 3` (3 hits). Go matches Python.
- **Passive shield combat lock & cooldown (`309102`/`309121`/`309103`)**: XML `BuffTemplate` defines trigger buffs with `iCoolTime=500` and `309121` ("cannot gain shield for 5000ms"), whereas Python (`pegasus_actions.py:58-85, 178-183`) implements an explicit 5000ms `self.combat` timer refreshed on any damage dealt (`amount > 0`) or received (`block_hit` with `amount > 0`), restoring `309111` after 5s out of combat or immediately on kill. Go matches Python.
