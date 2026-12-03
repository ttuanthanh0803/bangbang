# Tank Parity Review — Star Lord (`tank_starlord`, ID `10000089`)

- **Python oracle**: `server/domain/actions/starlord_actions.py` (`StarLordActions`)
- **Go implementation**: `server-go/internal/domain/tanks/starlord.go` (`StarLordBehavior`)
- **Go tests**: `server-go/internal/domain/tanks/starlord_parity_test.go`
- **Cross-file references**:
  - `server/domain/battle/tank_actions.py:384` (`364303` defense buff), `:825-828` (`364102/364105/364106/364107` 30% wound pool), `:1138` (`364303` 25% damage reduction)
  - `server-go/internal/domain/arena/actor.go:1015` (`364303`), `:1944` (`364102/364105/364106/364107`), `:2398` (`364303`)
  - `server/domain/battle/borrowed_e_rules.py:229` & `server-go/internal/domain/tanks/borrowed_e_rules.go:68` (`10000089: DisabledPassives: ["_burn"]`)
  - `server/domain/battle/borrowed_e.py:279-297` (slots `2, 10` CD reduction forwarded on borrowed E; slot `1` skipped for `10000089`)
  - `server/domain/bots/bot_ai03.py:8,14,29-34,52,149-157` & `server-go/internal/domain/bots/profiles_ai01_20.go:2025-2037`

---

## Function Parity Table

| Python (`StarLordActions`) | Go (`StarLordBehavior`) | Status | Notes |
|---|---|---|---|
| `SLOTS`, `BURNS`, `SPACE_BUFFS` | `starLordSlots`, `starLordBurns`, `starLordSpaceBuffs` | `match` | `{0:364100, 1:364201, 2:364301, 10:364401}`, `(364102,364105,364106,364107)`, `(364301..364305)` |
| `__init__` | `newStarLordBehavior` | `match` | Initializes `marks` map; needs `borrowed bool` field |
| — | `HandlesSlot0Cast` | `extra-in-go` | Returns `true` so `TankActor.executeCast` routes slot 0 to `StarLordBehavior.Cast` |
| — | `IsReady` | `extra-in-go` | Returns `s.ready != nil` for `TankActor.IsChannelingOrReady()` |
| — | `SetBorrowedMode` | `missing-in-go` | Needed by Kakashi borrowed E (`borrowed_e_rules.go:68`) to disable `_burn` and isolate donor CDs |
| `_cooldown` | `CooldownPacket` | `match` | Emits `1572` (`EncodeCooldown`) with `SLOTS[slot]` and `self.ID` |
| `on_spawn` | `OnSpawn` | `match` | Applies passive buff `364101` (skipped if `s.borrowed`) |
| `blocked` | `Blocked` | `match` | Blocks `attack`/`move` during `ready`/`jump`, and `attack` during `sweep` |
| `_speed` | `Speed` | `match` | Returns `0` while `ready != nil \|\| jump != nil` |
| `cc_immune` | `CCImmune` | `match` | Returns `true` while `jump != nil` |
| `info['untargetable']` | `IsUntargetable` | `match` | Returns `s.untargetable` |
| `info['damage_immune']` | `DamageImmune` | `match` | Returns `s.damageImmune` |
| `on_target_death` | `OnTargetDeath` | `match` | Deletes `victim.ID` from `s.marks` |
| `_end_jump` | `endJump` | `match` | Restores `untargetable`/`damageImmune`, settles `Position`/`Motion`/`ForcedUntil`, removes `364409`, calls `SyncSpeed` |
| `_end_sweep` | `endSweep` | `match` | Clears `s.sweep` and removes `364301..364305` |
| `interrupt` | `Interrupt` | `match` | Clears `s.ready` + emits `1583` (`364401`), calls `endJump`, calls `endSweep` if `!Alive`, calls `SyncSpeed` |
| `_damage` | `dealDmg` | `match` | Deals energy damage; on kill during active `sweep` (`gen == self.Generation && nowMS <= sweep.end`), heals 10% MaxHP + applies `364307` |
| `_valid_mark` | `validMark` | `match` | Validates target `Alive`, `Generation`, `marks[id] == mark`, `nowMS < end`, `HasBuff`, and `BuffVersion` |
| `_burn` | `applyBurn` | `diff` | Missing `if s.borrowed { return }` (`borrowed_e_rules.py:229`). Stack cap 4, 500ms stack CD, 2000ms duration, `364103` slow stacks, immediate +1000ms ticks |
| `_hit` | `hit` | `match` | Calls `dealDmg`, then `applyBurn` if `HPLoss > 0` |
| `_enemies` | `areaEnemyTargets` | `match` | Deterministic `ActorsInOrder()`, `Alive`, `Camp != self.Camp`, `IsAreaTargetable`, `Dist <= radius` |
| `_push` | `pushTarget` | `diff` | Uses mutating `target.StopPosition` instead of pure `PeekStopPosition` before `Interrupt`, passes `dir=0` to `SetMotion`, and emits `Direction: 0` via `emitMoveScene` |
| `_object` | inline in `Cast` closures | `match` | `364404` (+100ms, destroyed), `364402` (+400ms, destroyed), `364408` (+500ms, expired) |
| `_flight` | `HandleFlight` | `diff` | Missing `s.borrowed` handling in E explosion (must skip slot 1 CD reduction and preserve Kakashi's slot `2, 10` `SkillID`); `CheckAbsorbed` only run when `bestTgt != nil` and `proj.Pos` not updated |
| `_event` (`star_visual_remove`, `star_burn`, `star_burn_end`, `star_sweep`, `star_takeoff`, `star_land`) | closures in `applyBurn`, `Cast`, `queueSweep` | `diff` | `star_takeoff` closure passes `dir=0` to `SetMotion` and emits `Direction: 0` via `emitMoveScene` |
| `cast` | `Cast` | `diff` | Uses `startSlotCooldown` which passes `slot=-1` to `SkillCooldown`, emits duplicate `S1579`/`S1572` alongside `executeCast`'s `CooldownPacket`, and emits StarLord's `364201` CD when `s.borrowed` |

---

## Go-vs-Python Findings

### High Severity
1. **Duplicate/wrong-direction `MoveEvent` packets in `pushTarget` and `star_takeoff` (`starlord.go:339, 345, 413, 420`)**:
   - `pushTarget` calls `target.SetMotion(a, start, dest, 720, 0, 1, nowMS)` (`dir = 0`) and `star_takeoff` calls `cur.SetMotion(ar, curStart, mvDest, spd, 0, 4, dueMS)` (`dir = 0`). Because `dir != 8`, `TankActor.SetMotion` (`actor.go:645`) emits an extra `MoveEvent` with the start coordinate and `Direction: 0`.
   - Both functions then call `emitMoveScene` (`kit_helpers.go:52-60`), which emits a second `MoveEvent` with `Direction: 0` instead of `Direction: 8`. Python `combat_protocol.move_event` always sends a single `MoveEvent` with `direction = 8`.
2. **`pushTarget` mutates `target.Position` and clears `target.Motion` before `Interrupt` (`starlord.go:317`)**:
   - `pushTarget` calls `target.StopPosition(a, nowMS, false)`, which overwrites `target.Position` and sets `target.Motion = nil` unconditionally before `target.Behavior.Interrupt(a, target, "push", nowMS)` executes. Python `target.stop_position(now)` (`tank_actions.py:135-139`) is a pure query (`PeekStopPosition` in Go) and only mutates `target.position, target.motion` if `start != current`.
3. **Missing `SetBorrowedMode(bool)` for Kakashi borrowed E (`borrowed_e_rules.go:68`)**:
   - `borrowed_e_rules.go:68` specifies `10000089: {DisabledPassives: []string{"_burn"}}`, matching `borrowed_e_rules.py:229`. Because `StarLordBehavior` does not implement `arena.BorrowableBehavior`, Kakashi borrowing StarLord's E still applies StarLord's passive burn (`364102..364107`, `364103`, and periodic burn ticks), overwrites Kakashi's slot `1, 2, 10` `SkillID`s with StarLord's skill IDs on E explosion, reduces Kakashi's slot `1` cooldown (forbidden by `borrowed_e.py:282-287`), and emits StarLord cooldown packets during `Cast`.

### Medium Severity
4. **Cooldown calculation and duplicate packet emission in `Cast` (`starlord.go:361`)**:
   - `Cast` calls `startSlotCooldown` (`kit_helpers.go:77-84`), which invokes `skillCooldown(a, baseMS)` with `slot = -1` for slots `1, 2, 10` instead of `self.SkillCooldown(a, baseCD, slot)`, and emits `S1579` + `S1572` immediately before `TankActor.executeCast` (`actor.go:3543`) emits `CooldownPacket` (`S1572`) again. Python `cast` returns a single `S1572` (`[self._cooldown(slot)]`).
5. **`HandleFlight` `CheckAbsorbed` placement and `proj.Pos` update (`starlord.go:240-265`)**:
   - `proj.Pos` is not updated during flight ticks, and `a.CheckAbsorbed` is only checked inside `if bestTgt != nil && (!hasWall || bestFrac < wallFrac)` instead of before wall/target contact checks as in `TankActor.FlightStep` (`actor.go:3169`).

---

## Fixes Applied

Applied in `server-go/internal/domain/tanks/starlord.go` and verified in `server-go/internal/domain/tanks/starlord_parity_test.go`:
1. Added `borrowed bool` and `SetBorrowedMode(borrowed bool)` to `StarLordBehavior`; guarded `OnSpawn`, `CooldownPacket`, `applyBurn`, `Cast` CD skill ID/emission, and `HandleFlight` E cooldown reduction when `s.borrowed == true` (skipping slot `1` CD reduction and preserving host `SkillID` on slots `1`, `2`, and `10`).
2. Fixed `pushTarget` to query `target.PeekStopPosition(a, nowMS)` instead of mutating `StopPosition`, and fixed both `pushTarget` and `star_takeoff` to pass `dir = 8` to `SetMotion` and emit a single `arena.MoveEvent` with `Direction: 8`.
3. Fixed `Cast` to compute `self.SkillCooldown(a, baseCD, slot)` directly and only emit `S1572` via `emitCooldownSlot(..., false)` when `!s.borrowed && a.ActiveCaster != self` (letting `executeCast`'s `CooldownPacket` emit the single `S1572` on normal casts).
4. Moved `a.CheckAbsorbed` before wall/contact checks and updated `proj.Pos` in `HandleFlight`.
5. Added `victim != nil` nil-guard in `OnTargetDeath`.

---

## Shared-File Issues (deferred to Phase 3)

- `server-go/internal/domain/tanks/kit_helpers.go:52-60`: `emitMoveScene` leaves `MoveEvent.Direction = 0` instead of `8` (required by Python `combat_protocol.move_event` and `ImmediatePositions`).
- `server-go/internal/domain/tanks/kit_helpers.go:77-84` & `factory.go:325-341`: `startSlotCooldown` passes `slot = -1` to `SkillCooldown` for non-zero slots and emits `S1579` + `S1572` alongside `executeCast`'s `CooldownPacket` (`S1572`).
- `server-go/internal/domain/bots/profiles.go:260-298`: `DesiredRange` does not check active StarLord `sweep` to return `210` as in `server/domain/bots/bot_ai03.py:52`.
- `server-go/internal/domain/tanks/kakashi.go:939-940`: `KakashiBehavior.HandleFlight` calls `k.runDonor(a, self, s, false, nowMS, ...)` with `refunding=false`, whereas Python `borrowed_e.py:240` runs `_event` with `refunding=True`.

---

## Known Python Bugs (ADR-0005)

- None observed in `starlord_actions.py`.

---

## Skill Description vs Python Discrepancies

1. **Burn max stacks (4 vs 5)**: `SkillTemplate_table.xml` (`364401`) and `BuffTemplate_table.xml` (`364108` "燃烧5", `364103` `iStackCount=5`) describe up to 5 burn stacks, whereas `SkillTemplate_table.xml` (`364101`) and Python (`BURNS = (364102, 364105, 364106, 364107)`, `# User retained Q42: four stages`) cap burn at 4 stacks.
2. **Burn tick schedule**: `SkillTemplate_table.xml` (`364401`) describes burn dealing 10% energy damage per second for 2s; Python (matching the `364101` Vietnamese note) deals 2 ticks per application/refresh: immediately and +1000ms across a 2000ms window.
3. **Passive split between `364101` and `364401`**: `SkillTemplate_table.xml` (`364401` R passive text) lists the +50% basic bullet speed, +50% basic damage, +5% AS stack buff (`364109`), and burn on all damage, while `364101` lists +50% bullet speed and 4-stack burn with 0.5s stack CD; Python enables all of these passives from spawn.
4. **Space (`364301`) buff description duration (4s vs 3s)**: `BuffTemplate_table.xml` `szBuffDesc` for `364302`/`364303` mentions "持续4秒", while their `iPersistTime` is `3000` (3s), matching `364301` (`szDesc` 3s) and Python (`3000ms` sweep).
5. **Space (`364301`) kill-heal target filter**: `364301` XML states "击杀坦克时" (on killing a tank); Python (`was_alive and not target.alive`) triggers the 10% MaxHP heal + `364307` on killing any enemy actor.
6. **R (`364401`) windup vs travel wording**: `364401` `szDesc` says "0.5秒后跳跃至指定位置", while `iReadyTime` is `50` (50ms ready windup before takeoff in Python) and ~500ms (`speed = dist * 2`, `364409` `iPersistTime=500`) is the jump flight duration.
