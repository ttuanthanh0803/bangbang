# Parity Review Report: `pikachu` (`10000047`, `PikachuActions`)

- **Python oracle**: `server/domain/actions/pikachu_actions.py`
- **Go target**: `server-go/internal/domain/tanks/pikachu.go`
- **Go test**: `server-go/internal/domain/tanks/pikachu_parity_test.go`
- **XML references**: `TankBaseTemplate_table.xml` (`10000047`), `SkillTemplate_table.xml` (`321100`, `321101`, `321201`, `321211`, `321301`, `321311`, `321401`), `BuffTemplate_table.xml` (`321102`, `321111`, `321113..321115`, `321121..321124`, `321202..321205`, `321213`, `321221`, `321301..321304`, `321402`).

---

## Function Parity Table

| Python (`PikachuActions`) | Go (`PikachuBehavior`) | Status | Notes |
|---|---|---|---|
| `SLOTS`, `MARKS`, `__init__` | `pikachuSlots`, `pikachuMarks`, `newPikachuBehavior` | `match` | `rCount=2`, `rNextCharge` cleared, `ready/contact/discharge` nil. |
| — | `OnSpawn`, `syncRCharge` | `extra-in-go` | Registers `p.rNextCharge` with `Arena.Deadlines` and initializes `Cooldowns[0,1,2,10]` + `Charges` metadata. |
| — | `HandlesSlot0Cast`, `IsReady` | `extra-in-go` | Required Go `TankActor` behavioral hooks (`actor.go:218, 3558`). |
| `_cooldown(slot)` | `CooldownPacket`, `emitCD` | `diff` | `emitCD` checked `if a.ActiveCaster == self { return }`, suppressing `S1572` during `Arena.Step` -> `Update` (where `a.ActiveCaster == actor` and `a.CurrentSlot == -1`). |
| `update(now)` | `Update` | `match` | Loop `for p.rCount < 2 && p.rNextCharge.Due(nowMS)`, `SkillCooldown(a, 6000, -1)`, clears at 2 charges, emits CD (blocked by `emitCD` bug above). |
| `blocked(action, now)` | `Blocked` | `match` | Returns `p.ready != nil`. |
| `interrupt(now)` | `Interrupt` | `match` | Clears `ready`, emits `S1583`; if `!self.Alive`, clears `contact` and `discharge`. |
| `_mark(target, count, now, periodic=False)` | `applyMark` | `diff` | Go calls `removeBuffIDs` unconditionally on all 4 `pikachuMarks` even when absent (triggering extra `BuffVersions++` and `SyncSpeed` per absent mark), whereas Python checks `has_buff` first. |
| `on_bullet_hit(flight, target, now)` | `OnBulletHit` | `match` | Checks `SourceGeneration`, `Alive`, `SkillTemplate == 321100`, applies 1 non-periodic mark. |
| `_event('electric_ready')` | `Cast` queued windup (`150ms`) | `diff` | E dash calls `SetMotion(..., dir=0, kind=3)` (emits extra start `MoveEvent` with `Direction=0`) AND `emitMoveScene` (emits end `MoveEvent` with `Direction=0` instead of `8`). |
| `_event('electric_contact')` | `stepContact` | `match` | 20ms interval up to `dueMS+4000`, `ActorContact(..., 73)`, `1.85 * power` energy dmg, 2 marks, buff `321213`. |
| `_event('electric_discharge')` | `stepDischarge` | `diff` | Minor re-entrancy difference: `pos := cur.PositionAt(nowMS)` hoisted outside `ActorsInOrder()` loop instead of evaluated per target. |
| `_flight(flight, now)` | `HandleFlight` | `diff` | 1) `a.CheckAbsorbed` called inside `for _, c := range contacts` (skipped when `contacts` is empty, e.g., Aquaman 85px off-line). 2) Missing `_water_blocked_flight` water-wall truncation/expiration (`battle_runtime.py:450-480, 577-595`). 3) Bubble-sort instead of `sort.SliceStable`. |
| `cast(slot, start, dest, target_id, now)` | `Cast` | `match` | Slot guards, `Inside`/`start==dest`/`rCount==0`, cooldowns (`FireIntervalMS`, `8000`, `25000`, `1000`), windup `150ms`, Space `5000ms` buffs `321301..321304`. |

---

## Go-vs-Python Findings

### High Severity
1. **`emitCD` suppresses R recharge `S1572` packet inside `Arena.Step` -> `Update`** (`pikachu.go:88-90`, `136`):
   - `Arena.Step` (`arena.go:926-927`) sets `a.ActiveCaster = actor` and `a.CurrentSlot = -1` while calling `actor.Update(a, nowMS)`.
   - `emitCD` returned early whenever `a.ActiveCaster == self`, dropping `S1572` every time R recharged passively in `Update`.
2. **`HandleFlight` checks `a.CheckAbsorbed` inside `for _, c := range contacts`** (`pikachu.go:215-216`):
   - In Python (`battle_runtime.py:574`), `_aquaman_absorbs` runs *before* `_flight`. When Aquaman is dashing 85px off the projectile path (within Aquaman's 96px absorb radius, outside Pikachu R's `36+48=84px` hit radius) and no other enemy is in `contacts`, `contacts` is empty and Aquaman never absorbs `321401`.
3. **`HandleFlight` misses water-wall blocking (`_water_blocked_flight`)** (`pikachu.go:186-249`):
   - In Python (`battle_runtime.py:450-480, 577-595`), `321401` is stopped by `water_rects(due)`: `stepMS = max(prevMS, min(finishMS-1, prevMS + floor((nowMS - prevMS) * wf)))`, hits before the wall are resolved at `stepMS`, and the bullet expires (`ExpiredBullets`). Go `pikachu.go` omitted water-wall checking completely.

### Medium Severity
4. **E dash emits duplicate `MoveEvent` and wrong `Direction` (`0` instead of `8`)** (`pikachu.go:307, 321`):
   - `cur.SetMotion(ar, curStart, end, 720, 0, 3, dueMS)` passed `dir=0`, causing `actor.go:645` to emit a spurious `MoveEvent` at `curStart` with `Direction=0, Kind=3`, in addition to `emitMoveScene` at `finalEnd`.
   - `emitMoveScene` (`kit_helpers.go:52`) leaves `Direction: 0`, whereas Python `combat_protocol.move_event` packs `direction = 8`.

### Low Severity
5. **`applyMark` removes absent mark templates** (`pikachu.go:164`):
   - `removeBuffIDs(a, target, nowMS, pikachuMarks...)` calls `RemoveBuffByTemplate` on all 4 mark IDs even when not active, incrementing `BuffVersions` and calling `SyncSpeed` unnecessarily. Python checks `if target.has_buff(template, now)` first.
6. **`stepDischarge` hoists `cur.PositionAt(nowMS)` outside target loop** (`pikachu.go:382`):
   - Python calls `self.position_at(now)` inside the target loop; evaluating inside the loop preserves re-entrancy parity if a target's `OnDamage` hook moves Pikachu.
7. **`HandleFlight` uses manual bubble sort** (`pikachu.go:208-214`):
   - Replaced with `sort.SliceStable` per Go parity standards.

---

## Fixes Applied

Applied in `server-go/internal/domain/tanks/pikachu.go` and verified with `server-go/internal/domain/tanks/pikachu_parity_test.go`:
1. Updated `emitCD` guard from `a.ActiveCaster == self` to `a.ActiveCaster == self && a.CurrentSlot == slot`, so `Arena.Step` -> `Update` (`a.CurrentSlot == -1`) emits `S1572` when R recharges, while `executeCast` (`a.CurrentSlot == slot`) still emits `CooldownPacket` once. Also synced `syncRCharge(self)` before `SkillCooldown` on slot 10 in `Cast`.
2. Updated `HandleFlight` (`321401`):
   - Moved `a.CheckAbsorbed(self, proj, start, end, prevMS, nowMS)` before water-wall and `contacts` checks.
   - Added `a.WaterWallRects(nowMS)` check matching Python `_water_blocked_flight` (`stepMS`, clamped `end`, and `waterBlocked || stepMS >= finishMS` bullet expiration).
   - Replaced manual bubble-sort with `sort.SliceStable` and updated `proj.Pos = end` and `proj.Previous.Set(stepMS)`.
3. Updated E `electric_ready` callback: passed `dir = 8` to `cur.SetMotion` (eliminating duplicate start `MoveEvent`) and appended `arena.MoveEvent{..., Speed: 720, Direction: 8, Kind: 3}` directly to `ar.QueueSceneUpdate().Moves`.
4. Updated `applyMark`: guarded `RemoveBuffByTemplate` with `if target.HasBuff(tmpl, nowMS)` matching Python.
5. Updated `stepDischarge`: evaluated `cur.PositionAt(nowMS)` inside the `a.ActorsInOrder()` loop for re-entrancy parity.
6. Added 4 comprehensive parity tests in `pikachu_parity_test.go` (`TestPikachuParityBasicMarks5StackStunDamageAndReveal`, `TestPikachuParityEDashContactAuraAndInterrupt`, `TestPikachuParitySpaceDischargeMitigationAndDeathCleanup`, `TestPikachuParityRPierceUpdateCooldownWaterAbsorbAndShiftAll`). All 5 `TestPikachuParity*` tests pass.

---

## Shared-File Issues (Deferred to Phase 3)

1. `server-go/internal/domain/tanks/kit_helpers.go:52-60` (`emitMoveScene`): sets `Direction: 0` instead of `Direction: 8` (`combat_protocol.py:33`). Workaround applied locally in `pikachu.go` for E dash; shared helper not edited per file boundary.
2. `server-go/internal/domain/tanks/zoro.go:196` & `server-go/internal/domain/arena/actor.go:987, 3310` (`ZoroBehavior.AbsorbProjectile` / `CheckAbsorbed` vs `ProjectileBlockedInArena`): Python handles Zoro Space reflect (`351401`) inside `projectile_blocked` per contact in sorted order, whereas Go puts `351401` in `ZoroBehavior.AbsorbProjectile`, which `a.CheckAbsorbed` evaluates across the full segment before earlier hits in piercing projectiles.
3. `server-go/internal/domain/arena/actor.go:3497` (`HandleInput` `C503`): `Start` uses `int(pos.X)` / `int(pos.Y)` truncation instead of `pycompat.Round` (benign while `PositionAt` returns integer-rounded floats).
4. `server-go/internal/domain/bots/profiles_ai01_20.go:321, 1984-1996`: Bot AI03 Pikachu (`10000047`) lacks `discharge` / `contact` / `r_count == 2` state checks present in `server/domain/bots/bot_ai03.py:50, 118-125`.

---

## Known Python Bugs (ADR-0005)

1. **`_flight` (`321401`) double `S1572` emission on charge refill**: `pikachu_actions.py:203-206` calls `packets.extend(self.update(now))` (which appends `self._cooldown(10)` if `r_next_charge <= now` completes a charge) and then unconditionally appends `self._cooldown(10)` again on line 206. Ported faithfully in Go (`p.Update` + `p.emitCD`).
2. **Unfiltered `alive`/`camp` loops on E contact, Space discharge, and R flight**: None of the three AoE/pierce loops check `target.is_untargetable()` (though `damage()` skips `in_stasis()`). Intentionally hits stealthed enemies (revealing via `321102`) and matches Python faithfully.
3. **Dead-mid-loop continuation**: `electric_contact` and `electric_discharge` do not re-check `self.alive` inside the per-target loop if Pikachu dies from thorns/reflect on an earlier target in the same tick. Ported faithfully.

---

## Skill Description vs Python Discrepancies

1. **`Skill [321100]` Basic Attack damage school**: XML says `伤害类型：无`, `普通炮弹，造成基础伤害`, whereas Python `pikachu_actions.py:234` fires `321100` with `power = iEgAtk` and `school='energy'`.
2. **`Skill [321401]` R Passive stun/debuff durations & `Buff [321111, 321121..321124]` descriptions**:
   - `[321101]` says 5th stack stuns **0.75s** and applies +25% damage taken / -50% heal & shield for **2s** (matching `BuffTemplate_table.xml` `iPersistTime`: `321111=750ms`, `321113=2000ms`, `321114=2000ms`).
   - `[321401]` passive text says **1.5s** stun and **1.5s** debuff; `Buff [321111]` `szBuffDesc` says `1.5秒`; `Buff [321121..321124]` `szBuffDesc` say `1秒`. Python/Go always use `BuffTemplate_table.xml` `iPersistTime` (`750ms` / `2000ms`).
3. **`Skill [321401]` basic-attack scatter/triple-shot restriction**: XML says `普攻无法获得三连发或散弹效果`, but Python `guild_combat.extra_shots` and `map_objects.enhance_shot` do not special-case exclude `10000047` / `321100`.
4. **`Buff [321301..321304]` (Space) `iPersistTime`**: `BuffTemplate_table.xml` lists `iPersistTime=3000` (3s), while `Skill [321301]` XML description and Python (`duration=5000`) / Go (`5000`) use 5 seconds.
5. **`Skill [321301]` Space AoE radius**: XML has no `iRange` attribute; Python/Go hardcode `240`.
