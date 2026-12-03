# Tank Parity Review: zoro (`tank_zoro`, ID `10000077`, `ZoroActions` -> `ZoroBehavior`)

- **Python oracle**: `server/domain/actions/zoro_actions.py` (plus `server/domain/battle/tank_actions.py`, `server/domain/battle/melee_common.py`, `server/domain/battle/borrowed_e_rules.py`, `server/domain/bots/bot_ai05.py`)
- **Go target**: `server-go/internal/domain/tanks/zoro.go`
- **Go tests**: `server-go/internal/domain/tanks/zoro_parity_test.go`

---

## Function Parity Table

| Python (`ZoroActions`) | Go (`ZoroBehavior`) | Status | Notes |
|---|---|---|---|
| `__init__` | `NewZoroBehavior` / struct fields | `diff -> fixed` | Added `borrowed bool` for `BorrowableBehavior` (`SetBorrowedMode`) |
| `_cooldown` | `CooldownPacket`, `emitCD` | `match` | Slot 2 emits `count = spaceCount`, `nextCharge = spaceNextCharge`; other slots emit `-1, 0` |
| `on_spawn` | `OnSpawn` | `match` | Registers `&t.spaceNextCharge`, clears `t.reflections`, syncs Space charge slot, applies `351101` |
| `_mark` | `applyMark` | `diff -> fixed` | Applies `351111, 351112, 351113`; records `zoroMark` (`end = now+3000`, registered deadline); must skip when `t.borrowed` (`borrowed_e_rules.py` disables `_mark`) |
| `on_target_death` | `OnTargetDeath` | `match` | Pops mark, checks `end > now`, generations, `self.Alive`, `351112` version/source; resets slot 1 CD to `nowMS`, emits CD + `351121` scene event |
| `_basic_hit` | `basicHit` | `match` | Evaluates `marked` before `Damage(Basic: true)`; on hit while alive & same generation: refreshes mark, heals `0.25 * AttackerAP`, reduces slots `1, 10` CD by `500ms`, reduces `spaceNextCharge` by `500ms` |
| `_skill_hit` | `skillHit` | `match` | Snapshots `missing = MaxHP - HP` before damage; applies mark before damage; deals `proj.Raw` physical; if `351301`, deals `0.05 * missing` true damage and applies `351303` slow |
| `_flight` | `HandleFlight` | `match` | `351100` uses `piercingStep(..., pierce=false, 36.0)`; `351301, 351411` use `piercingStep(..., pierce=true, 36.0)` |
| `reflect_projectile` / `_event('zoro_reflect')` | `AbsorbProjectile` | `diff -> fixed` | Blocks `351401` projectiles; blocks reflected bullets without re-reflecting; queues `zoroReflect` (`end = now+2000`, `1.5 * iAttack`); needed guards for homing `TargetID != self.ID`, `HitsGen`, and `SharedHits` (shared-file bot immediate reply gap noted below) |
| `_reflect_reply` | `reflectReply` | `match` | Pops oldest `zoroReflect`, checks `Alive`, `Generation`, `end >= nowMS`, `start != dest`; fires `351411` (`1.5 * power`, physical, `Reflected: true`, `ThroughWalls: true`) |
| `handle` (`510`) | `HandleInput` | `match` | Intercepts `MsgCBattleAttack` (510), decodes `<Ihhhh` sceneID/dest, invokes `reflectReply`, returns `true` (never falls through to unsolicited basic) |
| `_speed` | `SpeedOverride` | `match` | Returns `0, true` while `t.ready != nil` |
| `blocked` | `Blocked` | `match` | Returns `true` while `t.ready != nil` or `BaseBehavior.Blocked(...)` |
| `interrupt` | `Interrupt` | `match` | Clears `t.ready` with `S1583 (351201)`, removes `351401, 351402`, calls `SyncSpeed` |
| `update` | `Update` | `diff -> fixed` | Advances `spaceNextCharge` up to `spaceCount == 3` using `SkillCooldown(a, 10000, -1)` (added safety clear if `spaceCount >= 3`); interrupts if `(ready != nil && SkillSealed(1)) || (HasBuff(351401) && SkillSealed(10))`; prunes expired `marks` |
| `_event('zoro_blink')` | `Cast` slot 1 `50ms` callback | `diff -> fixed` | Used `stripEnemyTargets` (+36px capsule padding & halfWidth=96) instead of `inStripEnemyTargets` (exact `in_strip(..., length, 96)`); also added `cur.Generation != cast.generation` check |
| `cast` | `Cast` | `match` | Handles slots `0, 1, 2, 10`; slot `0` handles `351204` 3-shot `(-15, 0, 15)` scatter with `SharedHits`; slot `10` applies `351401, 351402`; slot `2` fires `351301` (`3.22 * AP`, `ThroughWalls`) and starts `spaceNextCharge`; slot `1` runs `PrepareDisplacement` + 50ms `ready` windup + `emitSkillReadyScene` |

---

## Go-vs-Python Findings

### High
1. **E (`zoro_blink`) used `stripEnemyTargets` instead of `inStripEnemyTargets` (`zoro.go:397`)**:
   - Python (`zoro_actions.py:156-162`) calls `in_strip(target.position_at(now), cast['start'], self.position, min(432, math.dist(cast['start'], self.position)), 96)`, which tests exact rectangular containment with length `min(432, dist)` and **full width `96`** (half-width `48`, no `+36px` contact padding).
   - Go called `stripEnemyTargets(ar, cur, cast.start, ptFromInt(cur.Position), maxLen, 96, dueMS)`, which treats `96` as `halfWidth` (total width `192`) and adds `36px` capsule padding (`264px` effective width + `36px` endcaps), hitting enemies far outside Python's strip.
2. **Missing `BorrowableBehavior` (`SetBorrowedMode`) support (`borrowed_e_rules.py` / `borrowed_e_rules.go:62`)**:
   - Python (`borrowed_e_rules.py:242`, `borrowed_e_rules.go:62`) disables `_mark` when Kakashi (`10000055`) borrows Zoro's E (`10000077`).
   - `ZoroBehavior` did not implement `SetBorrowedMode(bool)`, so `kakashi.go:1123` could not suppress `applyMark` during borrowed E (`zoro_blink`), causing Kakashi to wrongly apply `351111/351112/351113` Oni marks.

### Medium
3. **`AbsorbProjectile` did not filter non-self homing bullets or already-hit piercing bullets (`zoro.go:196-203`)**:
   - In Python `tank_actions.py:1628-1637` and `melee_common.py:124-135`, a homing projectile only tests contact with its designated `target` (`[homing]`), and a piercing projectile skips actors already in `flight['hits']` before calling `projectile_blocked`.
   - Because Go's `Arena.CheckAbsorbed` (`actor.go:3310-3324`) and `piercingStep` (`kit_helpers.go:405`) invoke `AbsorbProjectile` across all enemies before `TargetID` / `HitsGen` / `SharedHits` checks, Zoro could intercept a homing bullet aimed at an ally or a piercing bullet that had already hit Zoro prior to `351401` activation.

### Low
4. **Defensive checks in `zoro_blink` callback and `Update` (`zoro.go:290, 388`)**:
   - Added `cur.Generation != cast.generation` check in the 50ms `zoro_blink` callback and cleared `t.spaceNextCharge` if `t.spaceCount >= 3` in `Update`.

---

## Fixes Applied

1. Switched E (`zoro_blink`) target selection in `server-go/internal/domain/tanks/zoro.go` from `stripEnemyTargets(..., maxLen, 96, dueMS)` to `inStripEnemyTargets(ar, cur, cast.start, ptFromInt(cur.Position), maxLen, 96, dueMS)`.
2. Implemented `SetBorrowedMode(borrowed bool)` on `ZoroBehavior` and gated `applyMark` with `if t.borrowed { return }`.
3. Added `proj.TargetID != 0 && proj.TargetID != self.ID`, `HitsGen`, and `SharedHits` guards at the top of `AbsorbProjectile`.
4. Added `cur.Generation != cast.generation` guard in `zoro_blink` and `if t.spaceCount >= 3 { t.spaceNextCharge.Clear() }` in `Update`.
5. Expanded `server-go/internal/domain/tanks/zoro_parity_test.go` with full-lifecycle `HandleInput` tests (basic/Oni mark heal+CDR+refresh+death reset, E `inStrip(96)` width/length & stun/silence interrupt, Space 3-charge regen + 5% missing-HP true damage + 351303 decaying slow, R 351401 absorb + `S1590`/`C510` reflect + homing/reflected filtering + `C510` non-basic behavior, `SetBorrowedMode(true)`, and `ShiftAll` + `ValidateNoUnregisteredTimeFields`).

---

## Shared-File Issues (Deferred to Phase 3)

1. **Bot Zoro reflection aim timing (`server-go/internal/domain/bots/controller.go:1090-1100` + `tanks/zoro.go:229-231`)**:
   - In Python (`zoro_actions.py:138-142` + `bot_ai05.py:66`), when a non-human bot Zoro absorbs a projectile, `zoro_reflect` immediately calls `self._reflect_reply(brain['aim'], now)` on the exact absorption tick `now`.
   - In Go, `tanks` cannot access `bots.Brain`, so `AbsorbProjectile` does nothing for `!cur.Human` and `bots/controller.go:1090-1100` instead sends `MsgCBattleAttack` (`C510`) once per bot AI tick while `actor.HasBuff(351401, nowMS)` is active. This delays bot reflection until the next bot tick, emits at most 1 reflection per tick, and drops queued reflections if `351401` expires before the next bot tick.
2. **`CheckAbsorbed` evaluated before `bestTarget` contact sorting (`server-go/internal/domain/arena/actor.go:3169`, `server-go/internal/domain/tanks/kit_helpers.go:405`)**:
   - In Python `tank_actions.py:1639-1652`, `projectile_blocked` is only evaluated on the closest contacted enemy (`min(contacts)`). In Go `FlightStep` (`actor.go:3169`) and `piercingStep` (`kit_helpers.go:405`), `CheckAbsorbed` runs before actor-contact sorting, allowing an absorber behind a front-line ally to intercept linear projectiles before the front ally is hit.
3. **`executeCast` buff `30105` cleanup (`server-go/internal/domain/arena/actor.go:3549`)**:
   - Python `tank_actions.py:1912-1913` removes both `358902` and `30105` on successful cast; `actor.go:3549` removes `358902` only.

---

## Known Python Bugs (ADR-0005)

1. **Pre-damage `missing` snapshot for Space (`351301`) true damage (`zoro_actions.py:103-112`)**:
   - `_skill_hit` computes `missing = target.max_hp - target.hp` *before* applying `3.22 * AP` physical damage, so the `5%` missing-HP true damage scales off pre-hit missing HP rather than post-hit missing HP. Ported faithfully in `zoro.go:161`.
2. **`C510` (`message == 510`) unconditionally suppressed as basic attack (`zoro_actions.py:198-205`)**:
   - `ZoroActions.handle` intercepts every `510` packet for `_reflect_reply` and never delegates to `super().handle(510, ...)`, so basic attacks must arrive as `C503` (slot `0`). Ported faithfully in `zoro.go:257-264`.

---

## Skill Description vs Python Discrepancies

1. **Passive Oni mark heal % (`[351101]` vs `[351401]` `szDesc`)**:
   - `[351101]` `szDesc` states `#PH_25%_IC#` (`25%`), whereas `[351401]` `szDesc` passive section states `#PH_50%_IC#` (`50%`). Python (`zoro_actions.py:93`) uses `D('.25')` (`25%`).
2. **E (`[351201]`) scatter duration & kill CD text**:
   - `[351201]` `szDesc` says scatter + 50% AS/MS all last `2秒` (`2s`), whereas `BuffTemplate_table.xml` gives `351204` (scatter, 3 uses) `iPersistTime=5000` (`5s`) while `351205`/`351206` have `iPersistTime=2000` (`2s`). Python `_buff(351204, now)` uses `5000ms` from XML.
   - `[351201]` `szDesc2` says "cooldown reduced by 10s on enemy death", whereas `[351101]`/`[351121]` and Python (`self.cooldowns[1] = now`) clear E's cooldown immediately.
3. **Space (`[351301]`) building damage & width**:
   - `[351301]` `szDesc` states 50% reduced damage to buildings (`剑波斩对建筑造成的伤害降低50%`), and `SkillTemplate_table.xml` sets `iWidth=120`. Python (`zoro_actions.py:102-119`) uses `piercing_step` (`contact_radius=36`) and applies full `3.22 * AP` physical + `5%` missing-HP true damage to all enemies including `map_object` buildings.
4. **R (`[351401]` / `[351411]`) control interrupt, silence text, and building damage**:
   - `[351401]` `szDesc` states "受到控制效果会打断该技能，剑气无法对建筑造成伤害" (CC interrupts R, sword qi cannot damage buildings). In Python, only stun (`effectType=30`) or silence sealing slot 10 (`skill_sealed(10)` in `update`) interrupts `351401` (root `36` and slows do not), and `_skill_hit` does not exclude `map_object` buildings for `351411`.
   - `BuffTemplate_table.xml` `351402` `szBuffDesc` says "沉默其他技能和普通攻击" (silence other skills and basic attack), whereas `fEffectValB='4'` (matching `[351401]` `szDesc` "格挡期间无法使用三千世界") only seals slot `2` (Space).
