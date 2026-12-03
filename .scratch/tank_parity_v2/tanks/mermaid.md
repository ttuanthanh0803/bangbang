# Tank Parity Review: mermaid (10000065 / MermaidActions)

- **Tank Key**: `tank_mermaid`
- **Tank ID**: `10000065`
- **Python Oracle**: `server/domain/actions/mermaid_actions.py` (`MermaidActions`), `server/domain/battle/borrowed_e_rules.py` (`65: dict(_hit=energy_hit)`), `server/domain/battle/tank_actions.py` (`340104` reduction)
- **Go Implementation**: `server-go/internal/domain/tanks/mermaid.go` (`MermaidBehavior`), `server-go/internal/domain/tanks/borrowed_e_rules.go` (`10000065`), `server-go/internal/domain/arena/actor.go` (`340104` reduction)
- **Go Tests**: `server-go/internal/domain/tanks/mermaid_parity_test.go`

---

## Function Parity Table

| Python (`mermaid_actions.py`) | Go (`mermaid.go`) | Status (Pre-Fix) | Notes |
|---|---|---|---|
| `SLOTS` | `mermaidSlots` | `match` | `{0: 340100, 1: 340201, 2: 340301, 10: 340401}` |
| `__init__` (`self.ready = None`) | `MermaidBehavior` struct | `diff` | Missing `borrowed bool` + `SetBorrowedMode` (`arena.BorrowableBehavior`) |
| `—` | `HandlesSlot0Cast` | `match` | Returns `true` so `executeCast` routes slot 0 to `MermaidBehavior.Cast` |
| `—` | `IsReady` | `match` | `t.ready != nil` |
| `_cooldown(slot)` | `CooldownPacket`, `emitCD`, `syncCooldownSlots` | `match` | Emits `1572` `<IBbQQI` with `SLOTS[slot]`, `count=-1`, `end=CooldownEnd(slot)` |
| `on_spawn(now)` | `OnSpawn` | `match` | Initializes cooldown slots and applies passive buff `340101` |
| `blocked(action, now)` | `Blocked` | `match` | Blocks move & attack while `ready != nil` |
| `_speed(now)` | `SpeedOverride` | `match` | Returns `(0, true)` while `ready != nil` |
| `update(now)` | `Update` | `match` | Calls `Interrupt` when `ready != nil && SkillSealed(2)` |
| `interrupt(now)` | `Interrupt` | `match` | Clears `ready`, emits `S1583 (self.ID, 340301)`, calls `SyncSpeed` |
| `_enemies(center, radius, now)` | `areaEnemyTargets` (`kit_helpers.go`) | `match` | Alive, enemy camp, `IsAreaTargetable`, `dist <= radius` |
| `_hit(target, raw, now)` | `hit` | `diff` | Missing `t.borrowed` (`energy_hit`) branch: Kakashi borrowed E must deal energy damage only without `340103` true damage proc or `(340102, 340103, 340104)` |
| `_burst(flight, center, now)` | `burst` | `match` | Hits `120`px enemies; if `len(targets) > 0 && Alive && SourceGeneration == Generation`, refunds `3000ms` CD on slot 10, grants `340403` shield (`1.5 * power`), emits `S1572` |
| `_flight(flight, now)` | `HandleFlight` | `diff` | `a.CheckAbsorbed` called inside contact loop checks ALL actors on first contact `c`, allowing a rear absorber to block/absorb before earlier `c.a` is hit (`340401` burst / `340301` pierce) |
| `_event('mermaid_geyser')` | `Cast` case `1` queued callback | `match` | Removes `340201`, spawns+removes `340202`, hits `120`px (`2.16 * power`), applies `340212`; survives caster death |
| `_event('mermaid_wave')` | `Cast` case `2` queued callback | `match` | Checks `ready == cast && Alive && Generation == cast.generation`, checks `SkillSealed(2)` -> `Interrupt`, clears `ready`, `SyncSpeed`, shoots `340301` (`4.44 * power`, `through_walls=true`) from `PositionAt(dueMS)` |
| `cast(slot, start, dest, target_id, now)` | `Cast` | `diff` | `if a.ActiveCaster != self` omits `!t.borrowed` guard around `emitCD` |

---

## Go-vs-Python Findings

### High
1. **Missing `BorrowableBehavior` / `SetBorrowedMode` (`energy_hit` isolation for Kakashi borrowed E)** (`mermaid.go:22-25, 98-108, 270-272`):
   - Python (`server/domain/battle/borrowed_e_rules.py:262`) sets `65: dict(_hit=energy_hit)`, replacing `MermaidActions._hit` when Kakashi (`10000055`) borrows Mermaid's E (`340201`). Under `energy_hit`, the geyser deals `2.16 * power` energy damage and applies E's knockup `340212`, but does **not** proc `340103` 10% max-HP true damage and does **not** apply passive buffs `(340102, 340103, 340104)`.
   - Go's `borrowed_e_rules.go:86` lists `10000065: {CustomOverrides: []string{"_hit:energy_hit"}}` and `kakashi.go:1122-1124` calls `SetBorrowedMode(true)`, but `MermaidBehavior` did not implement `arena.BorrowableBehavior`. Consequently, Kakashi borrowing Mermaid E in Go incorrectly procced `340103` true damage and applied `340102/340103/340104`.
2. **Pre-contact `a.CheckAbsorbed` inside `HandleFlight` contact loop intercepts earlier targets** (`mermaid.go:154-159`):
   - `a.CheckAbsorbed(...)` scans every enemy `ProjectileAbsorber` in the arena regardless of contact fraction `c.f`. Calling `a.CheckAbsorbed` inside `for _, c := range contacts` causes an absorber behind `c.a` (at a larger fraction along the segment, or outside `84px` for Aquaman's `96px` absorb) to expire/absorb the projectile on the very first contact `c` before `c.a` is processed.
   - In Python (`mermaid_actions.py:99-111`), contacts are processed in ascending `(hit, target.id)` order, and `self.projectile_blocked(target, now)` is evaluated only for the current `target`. Thus an earlier target in front of a reflect/absorb tank is hit first (`340401` bursts and blows up before reaching the rear tank; `340301` hits the front target before reaching the rear tank).

### Low
3. **Defensive cleanup & stable sort**:
   - `OnSpawn` can explicitly clear `t.ready = nil` on spawn/respawn.
   - `HandleFlight` can guard `max64(1, proj.Finish.AtMS-proj.Begin.AtMS)` against zero duration and use `sort.SliceStable` for `contacts`.

---

## Fixes Applied

1. Added `borrowed bool` field and `SetBorrowedMode(borrowed bool)` (`arena.BorrowableBehavior`) on `MermaidBehavior`.
2. Updated `hit` so when `t.borrowed` is true, it only calls `dealSchoolDamage(a, self, target, raw, combatmath.SchoolEnergy, 340101, nowMS)` (matching `energy_hit`).
3. Guarded `t.emitCD(a, self, slot)` in `Cast` with `&& !t.borrowed`.
4. Updated `HandleFlight` to check `ProjectileAbsorber` on `c.a` specifically inside the sorted `contacts` loop (matching `giong.go:238-246` and Python's per-contact ordering), plus `max64(1, ...)` duration guard and `sort.SliceStable`.
5. Cleared `t.ready = nil` in `OnSpawn`.
6. Expanded `mermaid_parity_test.go` with E2E parity tests via `arena.HandleInput` covering:
   - Basic `340100` (energy, does NOT apply/proc passive `340102/340103/340104`)
   - Passive `340102` decaying slow (`-50%` decaying `+3%` per 500ms), `340103` mark + `10%` max-HP true damage proc, `340104` `25%` damage reduction toward Mermaid, and shield-full-absorb skipping passive proc/debuffs
   - Slot 1 (`340201`) E geyser range clamp (`600px`), `800ms` delay, `1500ms` knockup `340212`, and surviving caster death
   - Slot 2 (`340301`) Space 500ms windup (`Blocked`/`Speed==0`/`50353`), stun/silence `1583` interrupt, `4.44 * power` piercing wave (`through_walls=true`, `156px` radius, `340302` knockup)
   - Slot 10 (`340401`) R orb (`2.05 * power`, `84px` contact, `120px` burst, single `3000ms` CD refund + `340403` `1.5 * power` shield regardless of victim count)
   - Ordered contact check (front enemy hit before rear `Zoro` `351401` reflect)
   - Kakashi (`10000055`) borrowed Mermaid E isolation (`SetBorrowedMode(true)` -> no `340103` proc, no `340102/340103/340104`)
   - `Arena.ShiftAll` pause/resume shifting across E geyser, Space windup, wave flight, and buff/shield timers.

---

## Shared-File Issues (Deferred to Phase 3)

- `server-go/internal/domain/tanks/zoro.go` (`ZoroBehavior.AbsorbProjectile`) and `server-go/internal/domain/tanks/tsubasa.go` (`TsubasaBehavior.AbsorbProjectile`) hardcode `geometry.TankContactRadius` (`36.0`) when checking `ActorContact` instead of using the projectile's effective contact radius (`84.0` for `340401`, `156.0` for `340301`). In Python (`mermaid_actions.py:95, 101`), `actor_contact(..., 156 if wave else 84)` adds Zoro/Tsubasa to `contacts` at the wider radius and `projectile_blocked` triggers reflection/expiration.
- `server-go/internal/domain/tanks/aquaman.go` implements `AbsorbProjectile` (96px during Q dash), whereas `server/domain/actions/aquaman_actions.py` does not absorb projectiles in Python.

---

## Known Python Bugs (ADR-0005)

None identified in `server/domain/actions/mermaid_actions.py`. (Note: `start == dest` check in `mermaid_actions.py:166` rejects casting E/Space/R at the caster's exact center; faithfully preserved in `mermaid.go:201`.)

---

## Skill Description vs Python Discrepancies

1. **Passive (`340101`) vs R (`340401`) XML text**: `340101` (`海洋意志`) `szDesc` only describes the 50% decaying slow and 10% max-HP true damage proc, omitting the 25% outgoing damage reduction toward Mermaid (`340104`), which is instead documented under `340401` (`洋流爆裂`) passive text. Both Python (`mermaid_actions.py:63`) and Go apply `(340102, 340103, 340104)` on every skill hit.
2. **E (`340201`) radius**: `SkillTemplate_table.xml` specifies `iSelectRange=110`, while Python (`mermaid_actions.py:136`) and Go use explosion radius `120`.
3. **R (`340401`) `iSelectRange=600` vs `iFlyRange=720`**: XML `iSelectRange=600` reflects client aim indicator range while `iFlyRange=720` (`iLifeTime=800`) governs projectile travel in Python and Go.
4. **Buff `340403` / `340101` `iDeadExist=1`**: `BuffTemplate_table.xml` has `iDeadExist=1`, whereas both Python (`tank_actions.py:893-907`) and Go (`actor.go:2043-2075`) remove all buffs/shields on death and re-apply `340101` on respawn.
