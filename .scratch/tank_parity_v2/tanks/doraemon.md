# Tank Parity Review: Doraemon (`10000080`, `DoraemonActions`)

- **Tank**: `doraemon` (`key=tank_doraemon`, `tank_id=10000080`, `class=DoraemonActions`)
- **Python Oracle**: `server/domain/actions/doraemon_actions.py`
- **Go Implementation**: `server-go/internal/domain/tanks/doraemon.go`
- **Go Tests**: `server-go/internal/domain/tanks/doraemon_parity_test.go`

---

## Function Parity Table

| Python (`DoraemonActions`) | Go (`DoraemonBehavior`) | Status (pre-fix) | Notes |
|---|---|---|---|
| `SLOTS` | `doraemonSlots` | `match` | `{0: 354100, 1: 354201, 2: 354301, 10: 354401}` |
| `__init__` | `NewDoraemonBehavior` | `diff` | `nextTick` uses raw `int64` instead of `arena.Deadline` / `ShiftDeadlines` |
| `_cooldown` | `CooldownPacket`, `emitCD` | `match` | Emits `1572` with `SLOTS[slot]` and `self.ID` |
| `on_spawn` | `OnSpawn` | `match` | Clears `ready`, syncs cooldown slots, applies `354101` |
| `is_untargetable` | `IsUntargetable` | `match` | True when buff `354121` is active |
| `is_area_targetable` | `AreaTargetableWhileUntargetable` | `match` | Remains area-targetable during `354121` flight (unless `baseUntargetable`) |
| `on_damage` | `OnDamage` | `match` | Applies `354111` (25% speed 2s); if `hp < max_hp * 0.3` and off 30s CD, applies `354121..354126` |
| `_end_flight` | `endFlight` | `match` | Removes `354121, 354122, 354124, 354125, 354126`, applies `354131` |
| `_speed` | `SpeedOverride` | `match` | Returns `0` while `ready != nil` |
| `blocked` | `Blocked` | `match` | Blocks while `ready != nil` |
| `interrupt` | `Interrupt` | `match` | Emits `1583` (`354301`), clears `ready`, removes portals on `!Alive`, syncs speed |
| `on_control` | `OnControl` | `match` | Interrupts `ready` on `nEffectType in (35, 66)` when `mask == 0 \|\| (mask & 4) != 0` |
| `update` | `Update` | `diff` | Missing cleanup of expired `nextTick` entries; otherwise matches |
| `_mark` | `mark` | `diff` | Registers ephemeral `mk.end` into `a.Deadlines` (slice leak) instead of `ShiftDeadlines` |
| `_trap_tick` | `trapTick` | `diff` | Ally branch missing `EffectBlocked` check; `nextTick` not shifted on `ShiftAll` |
| `_portal_enter` | `stepPortal` (enter) | `diff` | `emitMoveScene` emits `Direction: 0` instead of `8` |
| `_flight` | `HandleFlight` | `diff` | `354301` explosion missing `IsAreaTargetable` filter (hits fog `358902` / stasis); pull `emitMoveScene` emits `Direction: 0`; `doraPortal` deadlines registered globally instead of `ShiftDeadlines`; `total` lacks `max64(1, ...)` guard |
| `_event('dora_trap_open')` | `Cast` (slot 1 callback) | `match` | Removes `354202` warning, adds `354203` object, calls `trapTick(..., 0)` |
| `_event('dora_trap_tick')` | `trapTick` | `diff` | See `_trap_tick` |
| `_event('dora_space')` | `Cast` (slot 2 callback) | `diff` | `SyncSpeed` called after `Shoot` instead of before `Shoot` |
| `_event('dora_portal')` | `stepPortal` | `diff` | `emitMoveScene` emits `Direction: 0` instead of `8` |
| `_event('dora_exit')` | `stepPortal` (`dora_exit`) | `diff` | `removeBuffIDs(354404)` runs before `BlinkDestination`/`PortalSafeUntil`; `RestoreHP` passes stale `cur`; `emitMoveScene` emits `Direction: 0` |
| `cast` | `Cast` | `match` | Slot validation, `HandlesSlot0Cast`, `endFlight`, `aimedPoint`, `FreePosition`, `354201`/`354301`/`354401` |
| *(N/A)* | `ShiftDeadlines` | `missing-in-go` | Required to shift `marks`, `portals`, and `nextTick` cleanly on `Arena.ShiftAll` |

---

## Go-vs-Python Findings

### High
1. **Space (`354301`) explosion missing `IsAreaTargetable` filter (`doraemon.go:349`)**:
   - Python (`doraemon_actions.py:242`) iterates `enemies(self, area=True)`, which filters `a.is_area_targetable()` (excluding actors in `358902` fog stealth, stasis, or `untargetable`, while still hitting a flying Doraemon with `354121`).
   - Go (`doraemon.go:349`) only checked `!tgt.Alive || tgt.Camp == self.Camp || Dist(...) > 168`, omitting `!tgt.IsAreaTargetable(a, nowMS)`. As a result, Space hit stealthed (`358902`) and stasis targets in Go. Furthermore, the existing `doraemon_parity_test.go` asserted the wrong behavior ("hits stealthed p2").
2. **E Trap (`354201`) ally branch missing `EffectBlocked` check (`doraemon.go:257`)**:
   - Python (`doraemon_actions.py:135`) checks `if target.has_buff(354209, now) or target.effect_blocked(): continue`.
   - Go only checked `tgt.HasBuff(354209, nowMS)`. Actors implementing `EffectBlocked` (such as Zhuge) or in stasis would not be skipped by the `effect_blocked()` guard.

### Medium
3. **`nextTick`, `marks`, and `portals` pause/resume `ShiftAll` safety (`doraemon.go:57, 226, 339`)**:
   - `DoraemonBehavior.nextTick` stored raw `int64` timestamps (`nowMS + 500`) without implementing `ShiftDeadlines(deltaMS int64)`, so `Arena.ShiftAll` did not shift `nextTick`.
   - `mark` and `HandleFlight` called `a.RegisterDeadline(...)` for every ephemeral `doraMark` and `doraPortal`, leaking dead pointers into `a.Deadlines` over a match. Implementing `ShiftDeadlines` on `DoraemonBehavior` for `marks`, `portals`, and `nextTick` (converted to `arena.Deadline`) fixes both cleanly while keeping `passiveReadyAt` registered in `OnSpawn`.
4. **`MoveEvent` `Direction: 0` instead of `8` on Space pull, portal enter, and portal exit (`doraemon.go:361, 401, 418`)**:
   - Python's `move_event(dest, 0, 5)` encodes `direction=8` (`<IhhhBB`), which `ImmediatePositions` (`packets.go:1103`) checks (`Kind == 5 && Direction == 8 && Speed == 0`) to convert into `NotifyStopMove` (`1554`).
   - Go called `kit_helpers.go:emitMoveScene`, which leaves `Direction: 0`.
5. **`dora_exit` execution order and stale `cur` pointer (`doraemon.go:409-419`)**:
   - Python clears `dora_travel`, resolves `dest` & `blink_destination`, sets `position`/`motion`/`portal_safe_until`, and *then* calls `remove_buff(354404)`, `move_event`, `restore_hp`, `sync_speed`.
   - Go removed `354404` before `BlinkDestination`/`PortalSafeUntil` and passed the captured `cur` pointer instead of the freshly looked-up `c2` to `RestoreHP`.
6. **`dora_space` (`now+50`) `SyncSpeed` ordering (`doraemon.go:526-537`)**:
   - Python calls `self.sync_speed(now) + self.shoot(...)` (`sync_speed` before `shoot`), whereas Go called `cur.SyncSpeed` after `cur.Shoot`.

### Low
7. **`HandleFlight` (`354301`) `total` denominator guard (`doraemon.go:299`)**:
   - Guard `max64(1, proj.Finish.AtMS-proj.Begin.AtMS)` to prevent division by zero if `Begin == Finish`.
8. **`OnDamage` `passiveReadyAt` active check (`doraemon.go:124`)**:
   - Use `!t.passiveReadyAt.Active || nowMS >= t.passiveReadyAt.AtMS`.

---

## Fixes Applied

1. **`server-go/internal/domain/tanks/doraemon.go`**:
   - Added `!tgt.IsAreaTargetable(a, nowMS)` check in `HandleFlight` Space (`354301`) AoE explosion loop so fog-stealthed (`358902`) and stasis enemies are skipped while flying Doraemon (`354121`) remains hit.
   - Added `doraEffectBlocked(a, tgt, nowMS)` check (covering `InStasis` and `Behavior.EffectBlocked`) in `trapTick` ally branch.
   - Converted `DoraemonBehavior.nextTick` from raw `int64` to `*arena.Deadline`, implemented `ShiftDeadlines(deltaMS int64)` for `marks`, `portals`, and `nextTick`, removed ephemeral `a.RegisterDeadline` registrations from `mark` and `HandleFlight`, and added expired `nextTick` cleanup in `Update`.
   - Added local `doraEmitMoveScene` emitting `Direction: 8, Kind: 5, Speed: 0` (matching Python `move_event` and `arena.ImmediatePositions`) for Space pull, portal enter, and portal exit.
   - Fixed `dora_exit` ordering (`BlinkDestination` / `Position` / `PortalSafeUntil` before `removeBuffIDs(354404)`, `doraEmitMoveScene`, `RestoreHP`, `SyncSpeed`) and passed freshly looked-up `c2` to `RestoreHP`.
   - Fixed `dora_space` (`nowMS + 50`) ordering so `cur.SyncSpeed(ar, dueMS)` runs before `cur.Shoot(...)`.
   - Added `max64(1, proj.Finish.AtMS-proj.Begin.AtMS)` denominator guard in `HandleFlight` (`354301`) and `!t.passiveReadyAt.Active || nowMS >= t.passiveReadyAt.AtMS` check in `OnDamage`.
2. **`server-go/internal/domain/tanks/doraemon_parity_test.go`**:
   - Updated `TestDoraemonSlot0RejectPassiveFlightSpaceAreaTargetabilityAndRPortal` to verify Python-oracle AoE targetability (`358902` fog skipped, `354121` flying enemy hit & pulled with `Direction: 8`), slot-0 sealing during flight, `354131` on skill cancel, and `R` portal teleport + `213%` heal (`1658.17`) + `PortalSafeUntil` immunity.
   - Added `TestDoraemonETrapComboInterruptDeathAndShiftAll` verifying E trap ally cleanse/heal/resource (`1645.81`, `MP=50`), `EffectBlocked` skip, exact Python-oracle enemy tick & E+Space combo (`2704.043` -> `1560.377`, `354303` + `354304`), Space ready-windup silence interrupt (`1583`), `ShiftAll(+5000ms)`, death portal cleanup, and `ValidateNoUnregisteredTimeFields`.

---

## Shared-File Issues (Deferred to Phase 3)

1. **`server-go/internal/domain/tanks/kit_helpers.go:52-60` (`emitMoveScene`)**:
   - `emitMoveScene` constructs `arena.MoveEvent` with `Direction: 0` instead of `Direction: 8`. Python's `combat_protocol.move_event` always uses `direction = 8`, and `arena.ImmediatePositions` (`packets.go:1103`) requires `Kind == 5 && Direction == 8 && Speed == 0`. Affects all tanks calling `emitMoveScene`. Workaround applied locally in `doraemon.go` (`doraEmitMoveScene`) without touching `kit_helpers.go`.
2. **Other tanks missing `arena.ResourceProvider` (`server-go/internal/domain/tanks/`)**:
   - Python `doraemon_actions.py:140` calls `target._resource(30)` on allies defining `_resource` (24 tanks in `server/domain/actions/`). In Go, only 6 tanks (`chudu`, `timegoddess`, `baymax`, `athena`, `aquaman`, `tsubasa`) currently implement `arena.ResourceProvider`. `doraemon.go` correctly dispatches via `arena.ResourceProvider`; the remaining 18 tanks are tracked outside Doraemon.

---

## Known Python Bugs (ADR-0005)

1. **Standard MP tanks do not receive +30 MP from E trap (`doraemon_actions.py:140-145`)**:
   - Python checks `if hasattr(target, '_resource'): target._resource(30, ...)` rather than adding MP to `target.mp` for standard MP tanks. Ported faithfully via `arena.ResourceProvider`.
2. **Mirror / borrowed-E `dora_next_tick` stored on target (`doraemon_actions.py:154-155`)**:
   - Python stores `target.dora_next_tick` on `target` directly (shared across casts/sources). In Go it is stored per `DoraemonBehavior` (`t.nextTick`), which is equivalent for single-Doraemon teams.

---

## Skill Description vs Python Discrepancies

1. **Flight passive duration (`354101` vs `354401` / `BuffTemplate_table.xml` / Python)**:
   - `SkillTemplate_table.xml` `[354101]` `szDesc` states "持续3秒" (3 seconds), whereas `[354401]` `szDesc`, `BuffTemplate_table.xml` (`354121`..`354126` `iPersistTime=4000`), and Python all use **4 seconds** (`4000ms`).
2. **Flight passive untargetability vs AoE (`354101` vs Python)**:
   - `[354101]` `szDesc` states "无法被技能选中" (cannot be targeted by skills). Python sets `is_untargetable() == True` (blocks basic attacks, homing/direct projectile contact, Space projectile blocking, and portal entry) while overriding `is_area_targetable() == True` (so AoE skills still hit flying Doraemon unless otherwise untargetable).
3. **E Trap (`354201`) heal/MP values vs `BuffTemplate_table.xml` (`354209`/`354210`)**:
   - `[354201]` `szDesc` states 209% HP heal and 30 MP restore; `BuffTemplate_table.xml` `354209`/`354210` has stale `fFixParam='1.88'`, `fEffectValA='25'`, `iPersistTime='3000'`. Python matches `[354201]` `szDesc` (`2.09 * EgAtk`, `30` resource, `duration=3500` lockout).
4. **E Trap (`354201`) radius (`iSRangeParam=288` vs `84`)**:
   - `SkillTemplate_table.xml` `[354201]` lists `iSRangeParam='288'`, while Python uses radius `84`.
5. **R Portal (`354401`) travel delay (`1000ms`)**:
   - `[354401]` `szDesc` mentions invulnerability while inside the portal and for 0.5s after exiting; Python implements this as a `500ms` projectile flight (`iLifeTime=500`), `4000ms` portal duration polled every `50ms`, a `1000ms` stasis travel (`354404` + `dora_travel`), and `500ms` `portal_safe_until` on exit.
