# Tank Parity Review: Panther (`10000100` / `PantherActions`)

- **Python Oracle**: `server/domain/actions/panther_actions.py`
- **Go Implementation**: `server-go/internal/domain/tanks/panther.go`
- **Go Tests**: `server-go/internal/domain/tanks/panther_parity_test.go`
- **XML Reference**: `TankBaseTemplate_table.xml` (`10000100`), `SkillTemplate_table.xml` (`375100`–`375420`), `BuffTemplate_table.xml` (`375101`–`375430`)

---

## Function Parity Table

| Python (`PantherActions`) | Go (`PantherBehavior`) | Status | Notes |
|---|---|---|---|
| `SLOTS`, `OWN_BUFFS` | `pantherSlots`, `pantherOwnBuffs` | `match` | `{0: 375100, 1: 375201, 2: 375301, 10: 375401}` and 13 own buffs match. |
| `__init__` | `newPantherBehavior`, `HandlesSlot0Cast` | `match` | Initializes `combo = nil`; `HandlesSlot0Cast() == true`. |
| `_cooldown` | `CooldownPacket` | `match` | Encodes `S1572` with `SLOTS[slot]`, `count=-1`, `end=CooldownEnd(slot)`. |
| `on_spawn` | `OnSpawn` | `diff` | **Fixed**: Replaced `range pantherSlots` map iteration with deterministic `[4]int{0, 1, 2, 10}` order when initializing `Cooldowns`; applies `375101` & `375102`. |
| `blocked` | `Blocked` | `match` | Blocks when `combo != nil`. |
| `_speed` | `Speed` | `match` | Returns `0` when `combo != nil`. |
| `cc_immune` | `CCImmune` | `match` | Immune to CC when `combo.kind == "space"`. |
| `_valid` | `valid` | `match` | Checks `p.combo == c && self.Alive && self.Generation == c.generation`. |
| `_enemies` | `enemiesInRadius` | `match` | Uses `ActorsInOrder()`, `Alive`, `Camp != self.Camp`, `!IsUntargetable`, `Dist <= radius`, `TeamVisible`. |
| `_object` | `spawnTempObj` | `match` | Spawns object and schedules `RemoveObject(ident, destroyed)` (`destroyed=true` for `375326`). |
| `_finish` | `finish` | `diff` | **Fixed**: Now only removes buffs from `pantherOwnBuffs` that are actually present in `self.Buffs` instead of calling `RemoveBuffByTemplate` unconditionally on all 13 templates (which polluted `BuffVersions` and called `SyncSpeed` when `finished == true`). |
| `interrupt` | `Interrupt` | `match` | Delegates to `finish`. |
| `_motion` | `startDashMotion` | `match` | Sets motion, `ForcedUntil`, `cast.previous`, emits `MoveEvent`, queues 20ms `dashStep`. |
| `_dash` | `dashStep` | `diff` | **Fixed**: Replaced `geometry.CircleContact` with `arena.ActorContact(..., geometry.TankContactRadius)` so `MapActorRect` static obstacles/NPCs are hit accurately. |
| `_e_second` | `eSecond` | `match` | Falls back to nearest visible enemy within 336px if E1 target died/untargetable; 240px dash at 792 px/s; removes `375211`, applies `375220`. |
| `_r_hit` | `rHit` | `match` | Moves to target, deals `1.45*AD`, applies `375430` (root) and `375404/375405/375407(dur=-1)`, jumps back 336px in 700ms, queues `375406` at `+300ms` and `fireBombs` at `+800ms`. |
| `_bombs` | `fireBombs` | `match` | Fires 5x `375420` at `(-45, -22.5, 0, 22.5, 45)` deg for `1.94*AD` and calls `finish`. |
| `_flight` (`375100`) | `HandleFlight` (`375100`) | `match` | Returns `false` to delegate basic attack to `FlightStep`. |
| `_flight` (`375310`) | `HandleFlight` (`375310`) | `match` | Visual-only bullet; expires at `Finish`. |
| `_flight` (`375401`) | `HandleFlight` (`375401`) | `match` | Homing R dash; retargets via `S1562`, checks `CircleContact` & `ProjectileBlockedInArena`, calls `rHit` or `finish`. |
| `_flight` (`375420`) | `HandleFlight` (`375420`) | `diff` | **Fixed**: Replaced `geometry.CircleContact` with `arena.ActorContact(..., geometry.TankContactRadius)` for bomb impact; explodes in 96px AoE for `raw` + `375421`. |
| `_space_final` | `spaceFinal` | `match` | Calls `finish`, spawns `375323`/`375326`, deals `3.5*AD + 0.15*missingHP`, knocks back 144px at 720 px/s, applies `375309`. |
| `_space_hit` | `spaceHit` | `match` | Picks initial target or random visible enemy within 408px, blinks, swaps `375302`->`375305`/`375306(3800)` or shoots `375310`, deals `2.22*AD` in 72px AoE + `375309`, triggers `spaceFinal` if no enemies remain within 408px. |
| `on_target_death` | `OnTargetDeath` | `match` | Triggers `spaceFinal` if current Space target dies outside `resolving` and no visible enemies remain within 408px of Panther. |
| `_event` | Inline closures + `HandleFlight` | `match` | All scheduled callbacks check `valid` / `Actor` existence. |
| `handle` (`514`) | `HandleInput` (`MsgCBattleAim`) | `diff` | **Fixed**: Added `len(payload) == 8` length check matching Python `len(payload) == 8` (since `DecodeAimInput` allows `>= 8`). |
| `cast` | `Cast` | `diff` | **Fixed**: Slot 1 `PrepareDisplacement` now preserves `req.Start` when no stop-move handoff occurred (matching Python `if not handoff: body = start`). |

---

## Go-vs-Python Findings

1. **[High] `dashStep` and `HandleFlight(375420)` used `geometry.CircleContact` instead of `arena.ActorContact`** (`server-go/internal/domain/tanks/panther.go:209,620`):
   - Python calls `actor_contact(start, end, target, previous, now)`, which performs `rect_contact` against `actor.map_rect` for static map NPCs/objects (`MapActorRect`) and `circle_contact` for tanks.
   - Go called `geometry.CircleContact` directly, ignoring `MapActorRect` hitboxes during E1/E2 dashes and R bomb flights.
2. **[High] `finish()` unconditionally called `RemoveBuffByTemplate` for all 13 `pantherOwnBuffs`** (`server-go/internal/domain/tanks/panther.go:156-158`):
   - Python only calls `remove_buff(template, now)` when `(self.id, template) in self.active_buffs` and skips `sync_speed` when `finished` is True.
   - Go's `RemoveBuffByTemplate` unconditionally increments `BuffVersions[template]` and invokes `SyncSpeed` even when the buff is absent and even when `a.Finished()` is True.
3. **[Medium] `HandleInput(MsgCBattleAim)` accepted payloads longer than 8 bytes** (`server-go/internal/domain/tanks/panther.go:668`):
   - `arena.DecodeAimInput` checks `len(payload) < 8`, whereas Python checks `len(payload) == 8`.
4. **[Medium] `Cast` slot 1 discarded `req.Start` when `PrepareDisplacement` produced no handoff** (`server-go/internal/domain/tanks/panther.go:734-736`):
   - Python checks `if not handoff: body = start`; Go unconditionally overwrote `body` with `PrepareDisplacement` return value (`PositionAt(nowMS)`).
5. **[Low] `OnSpawn` iterated map `pantherSlots` in random order** (`server-go/internal/domain/tanks/panther.go:72`):
   - Replaced with deterministic slice order `[]int{0, 1, 2, 10}`.

---

## Fixes Applied

1. `server-go/internal/domain/tanks/panther.go`:
   - Replaced `geometry.CircleContact` with `arena.ActorContact(..., geometry.TankContactRadius)` in `dashStep` and `HandleFlight` (`375420` bomb branch).
   - Updated `finish` to scan `self.Buffs.ValuesView()` for each template in `pantherOwnBuffs` and call `self.RemoveBuff(a, inst.InstID, nowMS)` only when present.
   - Enforced `len(payload) == 8` in `HandleInput` for `protocol.MsgCBattleAim`.
   - Updated slot 1 `PrepareDisplacement` in `Cast` so `body` keeps `start` (`req.Start`) when no stop-move handoff occurred.
   - Changed `OnSpawn` cooldown slot initialization loop to iterate `[4]int{0, 1, 2, 10}` deterministically.
2. `server-go/internal/domain/tanks/panther_parity_test.go`:
   - Added end-to-end parity tests covering:
     - E1 -> E2 carry -> finish cleanup & `ShiftAll` pause/resume + `BuffVersions` not polluted for absent buffs.
     - Space 7-hit full sequence + early `spaceFinal` via `OnTargetDeath` + `375309` 50% heal & shield reduction + `375306` 3800ms duration + `ShiftAll`.
     - R homing -> `rHit` -> `375430` root -> jump -> `MsgCBattleAim` steering (including rejecting invalid length != 8) -> 5x `375420` bombs (`375421` 50% slow) + `ShiftAll` + interrupt cleanup.
     - `MapActorRect` contact parity on E dash and R bombs via `arena.ActorContact`.

---

## Shared-File Issues (Deferred to Phase 3)

1. `server-go/internal/domain/arena/arena.go:508` (`TeamVisible`): does not cap sight radius at `600` on map `40` and does not invoke `maya_map.visible_from` on maps `1`/`40` as Python's `bot_ai.py:team_visible`/`_visible_line` does. (Not modified per strict file-edit boundary.)

---

## Known Python Bugs (ADR-0005)

1. `server/domain/actions/panther_actions.py:426`: `_space_hit` post-hit check calls `self._enemies(pos, 408, now)` centered on `target.position_at(now)` (`pos`), whereas `on_target_death` (`line 437`) calls `self._enemies(self.position_at(now), 408, now)` centered on Panther's `blink_destination`. Ported faithfully to Go.
2. `server/domain/actions/panther_actions.py:346-347, 423-424`: Bomb AoE (`_flight` 375420) and Space hit AoE (`_space_hit`) do not pass `source_generation` on bomb `damage()` and do not break out of the victim loop early if `arena.pk['finished']` becomes true mid-loop, unlike `_dash` and `_space_final`; additionally, AoE victim loops (`341-345`, `364-368`, `418-422`) do not check `not target.is_untargetable()`. Ported faithfully to Go.

---

## Skill Description vs Python Discrepancies

1. **Skill `375301` (`王之狩猎` / Space)**:
   - `SkillTemplate_table.xml` specifies `iReadyTime=1000, iReadyEffect=375301`, whereas Python/Go execute immediately with a 600ms vanish windup (`375302`/`375308` = 600ms) and first strike at `now + 600`.
   - `BuffTemplate_table.xml` gives `375306` (`自身消失2`) `iPersistTime=3700`, whereas Python/Go override `duration=3800` so vanish persists until `space_final` (`600 + 3800 = 4400ms`).
   - `BuffTemplate_table.xml` gives `375309` (`王之狩猎`) only `nTypeParam=21, fEffectValA=-0.5` (healing reduction), while the skill text specifies both healing and shield effects reduced by 50%; Python (`tank_actions.py:793`) and Go (`actor.go:1795`) explicitly halve received shields too.
2. **Skill `375401` (`原始狂怒` / R)**:
   - `BuffTemplate_table.xml` gives `375407` `iPersistTime=700`, whereas Python/Go apply it with `duration=-1` and remove it in `_finish` at `now + 800` (100ms after the 700ms back-jump ends).
   - XML description places the +30% speed and collision-ignore passive under R (`375401`), while `TankBaseTemplate_table.xml` (`nSkill3=375101`, `nSkill5=375102`) and Python/Go apply buffs `375101` and `375102` on spawn.
3. **Skill `375220` (`E二段冲锋`)**:
   - `SkillTemplate_table.xml` lists `iRange=336, iSelectRange=336`, whereas Python/Go dash `240px` on E2 and use `336px` as the fallback target-search radius if the E1 victim died or became untargetable.
