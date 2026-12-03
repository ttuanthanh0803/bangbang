# Parity Review Report: `superman` (TankID `10000053`, `SupermanActions`)

- **Python oracle**: [`server/domain/actions/superman_actions.py`](file:///opt/project/BangBang_Offline/server/domain/actions/superman_actions.py)
- **Go implementation**: [`server-go/internal/domain/tanks/superman.go`](file:///opt/project/BangBang_Offline/server-go/internal/domain/tanks/superman.go)
- **Go tests**: [`server-go/internal/domain/tanks/superman_parity_test.go`](file:///opt/project/BangBang_Offline/server-go/internal/domain/tanks/superman_parity_test.go)
- **XML references**: `TankBaseTemplate_table.xml` (`10000053`), `SkillTemplate_table.xml` (`328100`, `328101`, `328201`, `328221`, `328231`, `328301`, `328304`), `BuffTemplate_table.xml` (`328101..328105`, `328111..328115`, `328121..328125`, `328131`, `328212`, `328222`, `328231..328235`, `328303`, `328304`, `328306`, `328307`)

---

## Function Parity Table

| Python Symbol | Go Symbol | Status | Notes |
|---|---|---|---|
| `SLOTS = {0: 328100, 1: 328201, 2: 328301}` | `supermanSlots` | `match` | Slot 10 (R) absent |
| `SupermanActions.__init__` | `NewSupermanBehavior` + `OnSpawn` | `match` | Slot 10 deleted in `OnSpawn` |
| `SupermanActions._cooldown` | `SupermanBehavior.emitCD` | `match` | Emits `1572` (`<IBbQQI`) with `owner=self.ID` |
| `SupermanActions.on_spawn` | `SupermanBehavior.OnSpawn` | `diff` | Defensively clear `t.dash = nil` on respawn; queue `stepAura` |
| `SupermanActions.interrupt` | `SupermanBehavior.Interrupt` | `match` | Clears `dash`, `Motion`, snaps `Position`, sets `ForcedUntil`, removes `328212`, `SyncSpeed` |
| `SupermanActions._event('superman_aura')` | `SupermanBehavior.stepAura` | `diff` | `stepAura` queued `dueMS+1000` before `removeBuffIDs`/`applyBuffIDs`; only checked `!ac.IsNPC` (not `ac.NPCTemplateID == 0`) |
| `SupermanActions._event('superman_dash')` | `SupermanBehavior.stepDash` | `diff` | `tgt.SetMotion` passed `dir=0` instead of `8`, emitting a duplicate `MoveEvent`; `tgt.IsNPC` check missing `tgt.NPCTemplateID == 0` |
| `SupermanActions._event('superman_landing')` | closure in `Cast` (`nowMS+1000`) | `match` | Removes warning `328311`, checks `tgt.Alive && tgt.Generation == tGen`, applies `328304`/`328307` and `2.62*power` + `328306` in `<=120`px |
| `SupermanActions.cast` (guards & slot 0) | `SupermanBehavior.Cast` + `HandlesSlot0Cast` | `match` | Guards `Blocked("attack")`, `SkillSealed`, `CooldownEnd`, `Inside(dest)`, `start==dest`; slot 0 calls `Shoot` + `emitCD` |
| `SupermanActions.cast` (slot 1 / E) | `SupermanBehavior.Cast` (slot 1) | `diff` | `SetMotion` passed `dir=0` instead of `8` (duplicate `MoveEvent`); `PrepareDisplacement` ignored `origin = origin if stopped else start`; `a.RegisterDeadline(&dash.previous)` leaked instead of `ShiftDeadlines` |
| `SupermanActions.cast` (slot 2 / Space) | `SupermanBehavior.Cast` (slot 2) | `diff` | `target.SetMotion` passed `dir=0` instead of `8`, emitting a spurious `MoveEvent` in `S1564` alongside `S1578` |
| `—` | `emitForceMove1578` | `match` | 17-byte `<IhhhhIB` payload matching Python `struct.pack('<IhhhhIB', ...)` |
| `—` | `SupermanBehavior.ShiftDeadlines` | `missing-in-go` | Needed to shift `t.dash.previous` cleanly without leaking entries into `a.Deadlines` |

---

## Go-vs-Python Findings

### Critical
*(None)*

### High
1. **Spurious `MoveEvent` emitted on `SetMotion` (`dir=0` vs `dir=8`) in 3 places** (`superman.go:141, 174, 242`):
   - `TankActor.SetMotion` (`actor.go:645`) automatically emits a `MoveEvent` in `S1564` whenever `dir != 8`.
   - In Slot 1 (`superman.go:141`), `self.SetMotion(..., 600, 0, 3, nowMS)` emits a `MoveEvent(startPt, dir=0, kind=3)` in addition to `emitMoveScene(..., Dest, 600, 3)` at line 155. Python only emits the single `self._move_event(self.motion[1], 600, 3)`.
   - In Slot 2 (`superman.go:174`), `target.SetMotion(..., spd, 0, 4, nowMS)` emits a spurious `MoveEvent(origin, dir=0, kind=4)` in `S1564`, whereas Python only emits `S1578` (`1578, <IhhhhIB`) and no `S1564` move.
   - In `stepDash` (`superman.go:242`), `tgt.SetMotion(..., 480, 0, 1, dueMS)` emits a spurious `MoveEvent(origin, dir=0, kind=1)` in addition to `emitMoveScene(..., Dest, 480, 1)` at line 245.
2. **Missing `ShiftDeadlines` and `Arena.Deadlines` leak on dash** (`superman.go:149-150`):
   - Each Slot 1 cast allocates a new `supermanDash` and calls `a.RegisterDeadline(&dash.previous)`. `DeadlineRegistry` never unregisters completed dashes, causing unbounded growth across casts, and `SupermanBehavior` lacked `ShiftDeadlines(deltaMS int64)`.

### Medium
3. **`PrepareDisplacement` fallback to `req.Start` in Slot 1** (`superman.go:140`):
   - Python does `origin, stopped = prepare_displacement(self, now, interrupt=False); origin = origin if stopped else start`.
   - Go unconditionally overwrote `origin` with `PrepareDisplacement` return value even when no forced-motion stop occurred. If `req.Start` differs from `PositionAt(nowMS)` when no forced motion was stopped, `origin` should remain `start`.
4. **`stepAura` queue order and `NPCTemplateID` filtering** (`superman.go:57, 61, 248`):
   - `stepAura` queued `dueMS+1000` before `removeBuffIDs`/`applyBuffIDs` (Python queues after).
   - `stepAura` (`!ac.IsNPC`) and `stepDash` (`!tgt.IsNPC`) did not also check `NPCTemplateID == 0` to match Python's `not a.info.get('npc_template')`.

### Low
5. **Defensive `t.dash = nil` in `OnSpawn`** (`superman.go:44-49`):
   - Reset `t.dash = nil` on spawn/respawn alongside `t.nearby = 0`.

---

## Fixes Applied

1. Changed `SetMotion` `direction` argument from `0` to `8` at all three sites (`Slot 1` dash, `Slot 2` throw, `stepDash` knockback) so `SetMotion` does not emit duplicate/spurious `MoveEvent`s.
2. Implemented `SupermanBehavior.ShiftDeadlines(deltaMS int64)` to shift `t.dash.previous` when `t.dash != nil`, and removed `a.RegisterDeadline(&dash.previous)`.
3. Preserved `origin = start` in Slot 1 when `PrepareDisplacement` did not stop active forced motion (`disp == before`).
4. Moved `t.stepAura(ar, ownerID, gen, dueMS+1000)` to the end of `stepAura`, checked `!ac.IsNPC && ac.NPCTemplateID == 0` in `stepAura` and `!tgt.IsNPC && tgt.NPCTemplateID == 0` in `stepDash`, and cleared `t.dash = nil` in `OnSpawn`.
5. Expanded `superman_parity_test.go` with E2E tests covering basic attack, passive aura stacks + NPC exclusion + death/respawn cleanup, Slot 1 dash + single `MoveEvent` + knockback + DR stack cap (4) + `Interrupt`, Slot 2 nearest visible throw + `S1578` without spurious `S1564` move + 1000ms landing AoE/stun + dead-target cancellation, and `ShiftAll` pause/resume during active dash & throw.

---

## Shared-File Issues (Deferred to Phase 3)

1. **`kit_helpers.go:52-60` (`emitMoveScene` omits `Direction: 8`)**:
   - Python `combat_protocol.move_event` (`server/domain/battle/combat_protocol.py:33`) packs `direction = 8` (`<IhhhBB`).
   - `server-go/internal/domain/tanks/kit_helpers.go:52-60` constructs `arena.MoveEvent` without setting `Direction: 8` (defaults to `0`). Affects Superman's Slot 1 dash and knockback move events (and all other tanks calling `emitMoveScene`).
2. **Reconnect snapshot (`1578` re-emit for in-flight `superman_landing` throw)**:
   - `server/adapters/persistence/battle_persistence.py:453-466, 688-690` detects pending `superman_landing` events on reconnect and emits `1578` with remaining duration `end - now` instead of standard `MoveEvent`. No equivalent `thrown` / `1578` reconnect logic exists in `server-go/internal/domain/arena/` or `server-go/internal/app/`.
3. **Bot AI13 mid-dash guard (`bot_ai13.py:85, 112` vs `server-go/internal/domain/bots/profiles_ai01_20.go`)**:
   - Python checks `if getattr(actor, 'ready', None) or getattr(actor, 'dash', None): return []` in `support_choices` and `choices` for AI13 (including `10000053`), preventing bots from attempting casts while dashing. `profiles_ai01_20.go` does not inspect `SupermanBehavior.dash`.

---

## Known Python Bugs (ADR-0005)

1. **`superman_landing` AoE loop does not check `enemy.is_untargetable()`** (`superman_actions.py:119-126`):
   - Filters only `enemy.alive and enemy.camp != self.camp and dist <= 120` (stasis is still blocked inside `damage()`/`_buff()`, while `358902` stealth / `info['untargetable']` enemies within 120px are still hit). Go preserves this exact behavior.
2. **`superman_landing` does not pass `source_generation` to `damage()`** (`superman_actions.py:125`):
   - If Superman dies and respawns within the 1000ms throw delay, `damage_credit` uses Superman's new `generation`. Go preserves this exact behavior.
3. **Passive aura (`328101..328125`) 100ms refresh churn** (`superman_actions.py:61-64`):
   - `superman_aura` ticks every 1000ms and re-applies `32810x/32811x/32812x` (`iPersistTime=1100`, `refresh=False`) even when `count == self.nearby`, emitting `S1559` + `S1558` every second. Go preserves this exact behavior.

---

## Skill Description vs Python Discrepancies

1. **Slot 1 (`328201` 冲刺飞行) undocumented 72px knockback**:
   - `SkillTemplate_table.xml` (`328201`) describes damage (`132%`), 0.5s stun, and up to 4 stacks of 15% damage reduction (`60%` max), without mentioning any knockback. Python (`superman_actions.py:89-97`) also pushes non-CC-immune targets 72px along `cast['direction']` at speed `480` (`kind=1`).
2. **`328231..328235` template range vs 4-stack cap**:
   - `BuffTemplate_table.xml` defines 5 buffs (`328231..328235`, where `328234` and `328235` are both `60%`), and `tank_actions.py:403, 1118` loops `range(328231, 328236)`, while `superman_actions.py:99` clamps `cast['count'] = min(4, cast['count'] + 1)` so `328235` is never applied.
3. **`328121..328124` `szBuffDesc` text vs `fEffectValA` / `328101` `szDesc`**:
   - `BuffTemplate_table.xml` `szBuffDesc` for `328121..328124` says `"能量护盾提高30%/60%/90%/120%"`, whereas `fEffectValA` is `0.1/0.3/0.6/1` (`10%/30%/60%/100%`), matching `328101`'s skill description (`10%/30%/60%/100%/150%`).
4. **`328131` `iDeadExist=1` vs death cleanup**:
   - `BuffTemplate_table.xml` marks `328131` with `iDeadExist='1'`, while Python `commit_hp` clears all active buffs on death and `on_spawn` re-applies `328131`.
5. **`328212` `iPersistTime=1000` vs dash duration**:
   - `BuffTemplate_table.xml` sets `328212` `iPersistTime='1000'`, while Python overrides `duration=duration` (up to `800ms` for 480px at speed 600) and explicitly removes `328212` when dash ends or is interrupted.
