# Tank Parity Review: `angel` (`10000061` / `AngelActions`)

- **Python oracle**: `server/domain/actions/angel_actions.py` (`AngelActions`)
- **Go implementation**: `server-go/internal/domain/tanks/angel.go` (`AngelBehavior`)
- **Go tests**: `server-go/internal/domain/tanks/angel_parity_test.go`
- **Cross-references audited**:
  - `server/domain/battle/tank_actions.py` (`defense_buff`: 336401/336503; `damage_immune`: 336108/336507/336301/336311; `damage` reductions: 336401/336503; `attr_bonus` exclusion: 336106)
  - `server/domain/battle/battle_runtime.py` (`SUPPORTED_TANKS`: 10000061)
  - `server/domain/bots/bot_ai12.py`, `bot_teamwork.py`, `bot_ai19.py`, `bot_ai.py` (`team_visible`)
  - `server-go/internal/domain/arena/actor.go`, `server-go/internal/domain/arena/arena.go`, `server-go/internal/domain/tanks/kit_helpers.go`, `server-go/internal/domain/bots/profiles_ai01_20.go`
  - `data/xmlpack/SkillTemplate_table.xml` (`336100`, `336101`, `336201`, `336211`, `336301`, `336401`, `336500`, `336501`, `336601`, `336701`)
  - `data/xmlpack/BuffTemplate_table.xml` (`336101`..`336109`, `336301`, `336302`, `336311`, `336314`, `336401`, `336402`, `336501`..`336503`, `336507`, `336702`)

---

## Function Parity Table

| Python (`AngelActions`) | Go (`AngelBehavior`) | Status | Notes |
|---|---|---|---|
| `SLOTS`, `FALLEN` | `angelSlots`, `angelFallen` | `match` | `{0:336100, 1:336201, 2:336301, 10:336101}` and `{0:336500, 1:336601, 2:336701, 10:336501}` |
| `__init__` | `NewAngelBehavior` | `match` | `fallen=false, ready=nil, sanctuary=nil` |
| `_skill(slot)` | `skill(slot)` | `match` | Returns Fallen or Holy skill ID by `fallen` |
| `_cooldown(slot, changed)` | `CooldownPacket`, `emitCD` | `match` | Overrides `CooldownPacket` for slots `{0,1,2,10}`; `emitCooldownSlot` handles S1579 for ID=1 when `changed=true` |
| `on_spawn(now)` | `OnSpawn` | `match` | Resets `fallen/ready/sanctuary`, applies `336401`, updates cooldown skill IDs and emits `changed=true` for `{0,1,2,10}` |
| `_speed(now)` | `SpeedOverride` | `match` | Returns `0` while `ready != nil` |
| `blocked(action, now)` | `Blocked` | `match` | Blocks all while `ready != nil`, blocks `"attack"` while `sanctuary != nil`, falls back to base |
| `interrupt(now)` | `Interrupt` | `match` | Clears `ready` and emits `S1583(self.ID, 336601)`; clears `sanctuary` only if `!Alive`; calls `SyncSpeed` |
| `update(now)` | `Update` | `match` | Calls `Interrupt` if `ready != nil && SkillSealed(1)` |
| `on_control(source, template, now)` | `OnControl` | `match` | Calls `Interrupt` if `ready != nil` and `nEffectType` in `(30, 35, 66)` |
| `_switch(start, dest, now)` | `switchForm` | `match` | Preserves `prepare_displacement(interrupt=False)` origin logic, swaps form buffs + `336109`, sets `kind=4` speed `720` motion & `ForcedUntil`, resets slot 1 CD to `0`, emits move + changed CDs |
| `_next_bounce(cast, pos, now)` | `nextBounce` | `match` | Cap 4 bounces, `ActorsInOrder()`, `!IsUntargetable`, ally or `TeamVisible`, unvisited, dist `<= 336`, `1.78 * 0.8^index * power`, shoots `336211` `ThroughWalls=true` |
| `_flight(flight, now)` | `HandleFlight` | `match` | Custom homing/retarget (`S1562`), `CircleContact`, `ProjectileBlockedInArena`/`CheckAbsorbed`, ally `RestoreHP` vs enemy energy `Damage`, chains `nextBounce` |
| `_event(now, 'angel_pull', ...)` | `Cast` slot 1 (Fallen) callback | `match` | Guard `t.ready == cast && cur.Alive`, emits `336601`, `SyncSpeed`, cone `408`/`20°`, `1.95` physical dmg, breaks if `Finished`, pulls non-CC-immune enemies `>72px` to `72px` via `PrepareDisplacement` + `MoveDestination` + `kind=5` move |
| `_event(now, 'angel_sanctuary', ...)` | `Cast` slot 2 (Holy) callback | `match` | Guard `t.sanctuary == sanc && cur.Alive`, 240px radius: allies get `336311` + `2.96` heal + `Cleanse`; targetable non-CC-immune enemies pushed `+240px` at speed `480` `kind=1`; self gets `336314` |
| `cast(slot, start, dest, target_id, now)` | `Cast` | `diff` | Go had extra `!a.Map.Inside(dest)` guard rejecting valid casts with out-of-bounds aim cursor (`dest`), whereas Python only rejects `start == dest` for slots `0`, `10`, and Fallen `1` |

---

## Go-vs-Python Findings

### Medium
1. **Extraneous `!a.Map.Inside(dest)` check in `AngelBehavior.Cast` (`server-go/internal/domain/tanks/angel.go:252`)**
   - Python `AngelActions.cast` (`server/domain/actions/angel_actions.py:231`) only checks:
     `if slot in (0, 10) and start == dest or slot == 1 and self.fallen and start == dest: return []`
   - Python `TankActions.handle` (`tank_actions.py:1847`) validates `self._inside((sx, sy))` (start) for `C510`, never `dest`, and `C503` does not validate `dest` against `_inside` either.
   - Because Go checked `!a.Map.Inside(dest)` in `Cast`, aiming a shot/dash/cone past the map border—or passing an out-of-bounds `(DX, DY)` on slot 2 (Space) or Holy E where `dest` is unused—was wrongly rejected in Go, whereas Python executes the cast (verified directly against Python `BattleArena`).
   - Additionally, `angel_parity_test.go:136` had a false assertion (`"C510 out of bounds"` using `DX: -500, DY: -500` expecting 0 packets) instead of testing out-of-bounds `SX, SY`.

---

## Fixes Applied
- `server-go/internal/domain/tanks/angel.go`: Removed `!a.Map.Inside(dest)` from `Cast` line 252 so `Cast` matches `AngelActions.cast` exactly.
- `server-go/internal/domain/tanks/angel_parity_test.go`:
  - Fixed `TestAngelSpawnHolyBasicAndSlot0StealthReject` to test out-of-bounds `SX/SY` rejection (`C510` start out of bounds) AND verify that out-of-bounds `DX/DY` (`DX: -500, DY: -500`) is accepted for Holy basic (`C510`) and Space (`C503` slot 2) just like Python.
  - Added regression assertions covering: Holy E `336211` orb continuing to hit/bounce after Angel dies mid-flight; Fallen E pull aiming outside map bounds (`DX: 2500, DY: 612`); same-tick Holy Sanctuary detonation + `336301`/`336302` expiry; and `HandleInput` raw `C503`/`C510` end-to-end coverage.

---

## Shared-File Issues (Deferred)
1. **`server-go/internal/domain/bots/profiles_ai01_20.go:1591-1611, 2616-2628`**: Bot AI12 (`case 10000061`) only implements Holy-form `support_choices` and `choices`, omitting Fallen-form branches (`bot_ai12.py:37-38, 63-82, 143-157`) and `sanctuary` / forced-motion guards.
2. **`server-go/internal/domain/arena/arena.go:508-538`**: `Arena.TeamVisible` omits Python `bot_ai.observable`'s non-turret/non-barrier `map_object` exclusion and map 1/40 `maya_map.visible_from` line-of-sight filter (used by `AngelBehavior.nextBounce`).

---

## Known Python Bugs (ADR-0005)
1. `AngelActions.cast` does not clamp/reject out-of-bounds `dest` (even for `C510` / `C503`).
2. `AngelActions._next_bounce` filters with `not a.is_untargetable()` rather than `a.is_area_targetable()`, and stores `generation=self.generation` in `cast` without checking it on bounce (`_flight` calls `self.damage(...)` using current `self.generation`).
3. `AngelActions._switch` removes `336101..336106` when switching Fallen → Holy (leaving 1s `336107`/`336108` to expire naturally) and `(336401, 336501, 336503)` when switching Holy → Fallen.
4. `AngelActions.cast` Holy E emits a dummy `336201` fire + immediate `blown_bullets` even when no bounce target exists within 336px.

---

## Skill Description vs Python Discrepancies
1. **`336701` (`灵魂禁锢`) damage multiplier**: `SkillTemplate` `336701` `szDesc` states `457%` physical damage, while `336301` `szDesc` states `455%`; Python uses `D('4.55')` (`455%`).
2. **`336201` vs `336211` (`圣光普照`) numbers & range**: `336211` `szDesc` lists `272%` self-heal, `204%` bounce, `-25%` decay, `iCoolTime=8000`, whereas `336201` `szDesc` lists `223%` self-heal, `178%` bounce, `-20%` decay, `iCoolTime=6000`, `iRange=408`. Python uses `336201` multipliers/cooldown (`2.23`, `1.78`, `0.8`, `6000ms`), `336211`'s `336` bounce radius and `iLifeTime=500`, and fires `336211` orbs after a dummy `336201` fire/blown bullet.
3. **`336301` (`圣洁之境/灵魂禁锢`) damage type header**: XML header lists `伤害类型：物理`, though Holy Sanctuary deals no damage (heals/cleanses/grants immunity and knocks back enemies).
4. **`336101` (`堕落` buff) range attribute**: `BuffTemplate` `336101` specifies `nEffectType=55, fEffectValA=432`, while XML description says Fallen range is `480` and Python shoots `336500` (`iFlyRange=480`).
