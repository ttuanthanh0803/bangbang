# Tank Parity Review: Hikari (`10000107`, `HikariActions` / `HikariBehavior`)

- **Python Oracle**: `server/domain/actions/hikari_actions.py`
- **Go Implementation**: `server-go/internal/domain/tanks/hikari.go`
- **Go Tests**: `server-go/internal/domain/tanks/hikari_parity_test.go`
- **XML Reference**: `TankBaseTemplate_table.xml` (`10000107`), `SkillTemplate_table.xml` (`382100`, `382101`, `382201`, `382301`, `382401`, `382501`, `382601`), `BuffTemplate_table.xml` (`382101`..`382608`)

---

## 1. Function Parity Table

| Python (`HikariActions`) | Go (`HikariBehavior`) | Status | Notes |
|---|---|---|---|
| `SLOTS` | `hikariSlots` | `match` | `{0: 382100, 1: 382201, 2: 382301, 10: 382401}` |
| `__init__` | `newHikariBehavior` | `match` | `eCount=2`, `eNextCharge` cleared, `ready=nil`, `temple=nil` |
| `(TankActions._cooldown)` / `_cooldown` | `CooldownPacket`, `emitCD` | `match` | Slot 1 emits `eCount` & `eNextCharge`; slot 2 emits `0` while `temple != nil` |
| `on_spawn` | `OnSpawn` | `diff` | Missing `borrowed` guard (Kakashi borrowed mode should not apply `382101`/`382102` or overwrite `Cooldowns`) |
| `_speed` | `SpeedOverride` | `match` | Returns `0, true` when `ready != nil` |
| `blocked` | `Blocked` | `match` | Returns `true` when `ready != nil` |
| `_near` | `areaAllyTargets`, `areaEnemyTargets` | `match` | Allied checks `alive`, same camp, `<= radius`; Enemy also checks `IsAreaTargetable` |
| `_inspire` | `inspire` | `diff` | Missing `borrowed` guard (`borrowed_e_rules.py` disables `_inspire` for `10000107`) |
| `_mark` | (inline in `impact`, `pulse`, `hikari_eye_tick`) | `diff` | Missing `borrowed` guard (`borrowed_e_rules.py` disables `_mark` for `10000107`) |
| `_impact` | `impact` | `diff` | Missing `borrowed` guard on `_mark` (`382111`..`382113`) |
| `_object` | `a.AddObject` + `a.Queue(... RemoveObject)` | `match` | Object lifetimes `380ms` (`382201`), `750ms` (`382401`), `550ms` (`382402`) |
| `interrupt` | `Interrupt` | `match` | Cancels `ready` (sets `8000ms` CD with CDR, emits `S1583` + `S1572`, removes `382322`); ends `temple` on `!Alive`; calls `SyncSpeed` |
| `update` | `Update` | `diff` | Should guard `borrowed` (`if h.borrowed { return }`); otherwise matches `ready && SkillSealed(2)` -> `Interrupt` and `while e_next_charge <= now` |
| `_end_temple` | `endTemple` | `match` | Clears `temple`, sets `30000ms` CD with CDR, removes `382301..382304`, applies `382331`, emits `S1572(2)` |
| `_pull` | `pullTarget` | `diff` | Uses mutating `target.StopPosition(a, nowMS, false)` instead of pure `target.PeekStopPosition(a, nowMS)` before `Interrupt` |
| `_pulse` | `pulse` | `match` | Cleanses allies, applies `382121`, heals `10%`/`5%` of `cast.maxHP`; deals `10%`/`5%` missing HP true dmg to enemies, checks `a.Finished()`, applies `_mark`, `382605..382608`, pulls alive enemies |
| `_flight` | `HandleFlight` | `match` | Slot 0 (`382100`) falls back to base `FlightStep`; slot 1 (`382201`) uses contact radius `72`, tie-break by `tgt.ID`, `CheckAbsorbed` + `ProjectileBlockedInArena`, `382201` object + `168` AoE `impact` + `382213`/`382214` |
| `_event` (`hikari_eye`, `hikari_eye_tick`) | inline closures in `Cast` (`case 10`) | `match` | `750ms` delay -> `382402` (`550ms`) + `168` AoE energy `impact` + `382412` + 3x `1500ms` periodic true dmg ticks checking `Alive`, `Generation`, `HasBuff(382412)`, `BuffVersion(382412)` |
| `_event` (`hikari_ready`, `hikari_pulse`) | inline closures in `Cast` (`case 2`), `queuePulse` | `match` | `1000ms` windup checks `h.ready == cast`, `Alive`, `Generation`, `SkillSealed(2)`; emits `S1564` skill, applies `382301..382304`, runs pulses 1/2/3 at `+0/+1500/+3000ms` |
| `cast` | `Cast` | `diff` | `cast.maxHP` not cloned (`cloneDec`); `syncECharge` overwrites host `Cooldowns[1]` if borrowed |
| — | `HandlesSlot0Cast`, `IsReady` | `extra-in-go` | Required Go `arena.TankActor` capability interfaces for slot 0 override and `IsChannelingOrReady()` |
| — | `syncECharge`, `syncCooldownSlots` | `diff` | `syncCooldownSlots` iterates Go map `hikariSlots` (non-deterministic order); missing `borrowed` guard |
| — | `SetBorrowedMode` | `missing-in-go` | Required by `arena.BorrowableBehavior` (`kakashi.go` + `borrowed_e_rules.py` `10000107: ('_mark', '_inspire')`) |
| — | `ReduceENextCharge` | `missing-in-go` | Required by `arena.ENextChargeReducer` (`guild_combat.go` Guild skill `3300` vs `guild_combat.py:289-292`) |

---

## 2. Go-vs-Python Findings

### High
1. **Missing `SetBorrowedMode(bool)` (`arena.BorrowableBehavior`)**:
   - Python `borrowed_e_rules.py:233` (`10000107: ('_mark', '_inspire')`) suppresses Hikari's `_mark` (`382111..382113`) and `_inspire` (`382121..382123`) when Kakashi borrows Hikari's E (`382201`).
   - `kakashi.go:830-832` calls `bb.SetBorrowedMode(true)` on `donor`, and `borrowed_e_rules.go:75` documents `10000107: {DisabledPassives: []string{"_mark", "_inspire"}}`.
   - Because `HikariBehavior` did not implement `SetBorrowedMode(bool)`, borrowed Hikari E in Go erroneously granted `382121/382122/382123` to Kakashi and allies, applied `382111..382113` marks to hit enemies, and mutated Kakashi's slot 1 `Charges` via `syncECharge`.

2. **Missing `ReduceENextCharge` (`arena.ENextChargeReducer`)**:
   - Python `guild_combat.py:289-292` reduces `actor.e_next_charge = max(now, actor.e_next_charge - 10000)` and calls `actor.update(now)` when Guild skill `3300` is used.
   - Go `guild_combat.go:630-635` dispatches to `ENextChargeReducer.ReduceENextCharge(a, actor, 10000, nowMS)` when implemented, and otherwise only edits `Cooldowns[1].NextCharge` without touching `HikariBehavior.eNextCharge`.
   - Without `ReduceENextCharge`, Guild skill `3300` failed to recharge Hikari's E charge in `HikariBehavior.Update`.

### Medium
3. **`pullTarget` mutates `target.Position` / `target.Motion` early via `StopPosition`**:
   - Python `hikari_actions.py:118-123` uses pure query `start = target.stop_position(now)` and only sets `target.position, target.motion = start, None` before `target.interrupt(now)` when `start != current`.
   - Go `hikari.go:200` called `target.StopPosition(a, nowMS, false)`, which unconditionally mutates `target.Position` and clears `target.Motion = nil` even when `start == cur`, before `target.Behavior.Interrupt(a, target, "pull", nowMS)` runs. Using `target.PeekStopPosition(a, nowMS)` matches Python's pure query semantics.

### Low
4. **Non-deterministic map iteration in `syncCooldownSlots` and uncloned `maxHP` snapshot**:
   - `hikari.go:67` iterated `range hikariSlots`; iterating fixed slice `[]int{0, 1, 2, 10}` keeps `Cooldowns` insertion order deterministic.
   - `hikari.go:390` stored `self.MaxHP` pointer directly in `hikariTemple.maxHP`; using `cloneDec(self.MaxHP)` guarantees snapshot immutability matching Python `Decimal`.

---

## 3. Fixes Applied (Planned in `hikari.go` & `hikari_parity_test.go`)

1. Add `borrowed bool` field and `SetBorrowedMode(borrowed bool)` to `HikariBehavior`:
   - Guard `OnSpawn`, `Update`, `syncECharge`, `syncCooldownSlots`, `emitCD`, `inspire`, and `_mark` application in `impact` with `h.borrowed`.
2. Add `ReduceENextCharge(a *arena.Arena, self *arena.TankActor, deltaMS, nowMS int64) bool` to `HikariBehavior` to shift `h.eNextCharge` (clamped `>= nowMS`) and sync slot 1 charges.
3. Replace `target.StopPosition(a, nowMS, false)` with `target.PeekStopPosition(a, nowMS)` in `pullTarget`.
4. Iterate `[]int{0, 1, 2, 10}` in `syncCooldownSlots` and clone `self.MaxHP` with `cloneDec` when creating `hikariTemple`.
5. Expand `hikari_parity_test.go` with full-lifecycle `HandleInput` + `ShiftAll` tests covering:
   - Slot 0 energy basic + slot 1 (E) charge consumption/regen + CDR + splash damage/wound/shield-block/slow + passive `_inspire`/`_mark` + `ShiftAll` pause/resume.
   - Slot 2 (Space) windup silence/speed=0/interrupt (`8000ms` CD) -> active 3-pulse temple (cleanse, `382121`, `10%/5%/5%` heal, `10%/5%/5%` missing HP true dmg, `382605..382608` stacking, `pullTarget` with `PeekStopPosition`, end-of-temple `30000ms` CD + `382331`), plus death during active temple.
   - Slot 10 (R) `600px` aim clamp, `750ms` delay, `168px` impact + `382412` 3x `1500ms` periodic ticks + `382422` slow + cleanse cancellation.
   - Guild skill `3300` (`ReduceENextCharge`) and Kakashi borrowed mode (`SetBorrowedMode(true)`).

---

## 4. Shared-File Issues (Deferred to Phase 3)

- None found in `arena/` or `kit_helpers.go` for Hikari. (Note: `bots/profiles_ai01_20.go` bot AI for `10000107` relies on `SkillSealed(2)`/`CooldownEnd(2)` rather than checking `temple != nil` directly like `bot_ai06.py:120,183`, which is harmless since `382303` seals slot 2 and `Cast` rejects `h.temple != nil`.)

---

## 5. Known Python Bugs (ADR-0005)

- **Stale past timestamps in `_cooldown`**: `HikariActions._cooldown` packs `self.cooldowns[slot]` directly without clamping expired timestamps to `0` (minor; Go `CooldownPacket`/`emitCD` mirrors `self.CooldownEnd(slot)` faithfully).
- **Space cooldown set at `cast()` then overwritten at `_end_temple()`**: Python sets `self.cooldowns[2] = now + skill_cooldown(30000, 2)` at `cast()` time even though `_cooldown(2)` masks it to `0` during `self.temple`, then sets `self.cooldowns[2] = now + skill_cooldown(30000, 2)` again at `_end_temple()`. Go mirrors this exact behavior.

---

## 6. Skill Description vs Python Discrepancies

1. **Basic Attack `[382100]`**: XML `szDesc` says `伤害类型：无 ... 普通炮弹，基础属性伤害` (usually physical `iAttack`), whereas Python deals `school='energy'` using `iEgAtk`.
2. **Passive `[382101]` `BuffTemplate.szBuffDesc` vs `[382401]` `szDesc`**: `BuffTemplate[382101]` stale `szBuffDesc` claims `-15%` attack, defense, and attack speed; `[382401]` `szDesc` and Python apply `382111/382112/382113` (`-10%` per stack up to 3 stacks = `-30%` attack, move speed, and heal received).
3. **Buff `[382121]` (`风挽之歌`)**: Space `[382301]` description says `获得1次【风挽之歌】效果` (1 block), while R `[382401]` says `0.5秒内抵挡来自敌方的飞行道具` (0.5s duration). Python uses `382121` (`500ms` duration, blocks all enemy projectiles while active) for both.
4. **E `[382201]` splash radius**: XML `SkillTemplate` has `iWidth=72, iSelectRange=600`; Python uses `72` for projectile contact and `168` (`EffectTemplate`) for splash AoE, with `through_walls=True`.
5. **Space `[382301]` `BuffTemplate[382301]` & `[382605..382607]`**:
   - `BuffTemplate[382301]` stale `szBuffDesc` says `持续9秒`, whereas `iPersistTime=2750` and Python runs 3 pulses over `3000ms` (`T+1000, T+2500, T+4000`).
   - `BuffTemplate[382605]` `szBuffDesc` mentions armor penetration reduction (`攻击穿透`), whereas XML skill description and Python only reduce attack speed (`382605`, param 10), move speed (`382606`, param 11), and basic bullet speed (`382607`, param 23). Also `iAspect` is `1` in XML, so `Cleanse` does not remove `382605..382607`.
6. **R `[382401]` AoE radius & `BuffTemplate[382412]`**:
   - XML `SkillTemplate[382401]` has `iSelectRange=144`, while Python uses `168` (matching `EffectTemplate[382411]` `iRange1=168`).
   - `BuffTemplate[382412]` stale `szBuffDesc` claims `每1.5受到一次自身失血15%的伤害...持续5秒`, whereas `[382401]` `szDesc` and Python deal `5%` missing HP per `1.5s` for `4.5s` (3 ticks).
