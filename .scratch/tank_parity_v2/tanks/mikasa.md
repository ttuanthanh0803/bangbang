# Tank Parity Review: mikasa (`tank_mikasa`, ID `10000078`)

- **Python oracle:** `server/domain/actions/mikasa_actions.py` (`MikasaActions`)
- **Go implementation:** `server-go/internal/domain/tanks/mikasa.go` (`MikasaBehavior`)
- **Go tests:** `server-go/internal/domain/tanks/mikasa_parity_test.go`
- **Cross-references checked:** `server/domain/battle/tank_actions.py`, `server/domain/battle/battle_runtime.py`, `server/domain/battle/melee_common.py`, `server/domain/battle/combat_math.py`, `server/domain/battle/crystal_combat.py`, `server/domain/battle/guild_combat.py`, `server/domain/battle/combat_protocol.py`, `server/domain/bots/bot_ai08.py`, `server-go/internal/domain/arena/actor.go`, `server-go/internal/domain/arena/guild_combat.go`, `server-go/internal/domain/arena/crystal_combat.go`, `server-go/internal/domain/tanks/factory.go`, `server-go/internal/domain/tanks/kit_helpers.go`, XML tables (`TankBaseTemplate_table.xml`, `SkillTemplate_table.xml`, `BuffTemplate_table.xml`).

---

## Function Parity Table

| Python (`MikasaActions`) | Go (`MikasaBehavior`) | Status | Notes |
|---|---|---|---|
| `SLOTS` | `mikasaSlots` | `match` | `{0: 352100, 1: 352201, 2: 352301, 10: 352401}` |
| `__init__` | `NewMikasaBehavior` | `match` | `eCount = 3`, `spaceCount = 3`, `MP` set in `OnSpawn` (`iMp=150`) |
| `_cooldown` | `CooldownPacket`, `emitCD` | `diff` | `emitCD` duplicated `CooldownPacket` without `Active` / `max64(0, ...)` guards |
| `_resource` | `resource` (and missing `AddResource`) | `diff` | Go checked `self.InStasis(nowMS)` instead of `self.NoelBoxID != 0`, used fallback `100` instead of `150`, and missed `arena.ResourceProvider` (`AddResource`) |
| `on_spawn` | `OnSpawn` | `match` | Registers deadlines, resets state, applies `352101`, queues 1000ms `stepEnergy`, emits initial `MP` |
| `damage` | `InverseArmor: true` in `Cast` / `stepDash` | `diff` | In Python, `MikasaActions.damage` forces `inverse_armor=True` for all `'physical'` damage; Go sets it at Mikasa's own call sites, but `launchMapAmmoExtra` in `actor.go` does not propagate `InverseArmor` (shared issue) |
| `_speed` | `SpeedOverride` | `match` | Returns `0` while `ready != nil \|\| hook != nil` |
| `blocked` | `Blocked` | `match` | Blocks while `ready != nil \|\| hook != nil` or base `Blocked` |
| `cc_immune` | `CCImmune` | `match` | Returns `true` when `dash != nil \|\| self.HasBuff(352404, nowMS)` (covering slows too) |
| `_end_reload` | `endReload` | `match` | Clears `reload`, starts 7000ms (with CDR) CD on slot 10, removes `352404/352405/352407`, emits CD |
| `cleanse` | `cleanseAll` | `diff` | `cleanseAll` matches when called from R cast/windup, but `actor.go` `Cleanse` has no `Behavior` hook for external cleanses (shared issue) |
| `remove_buff` | `RemoveBuff` | `match` | Triggers `endReload` when `352406` is removed (broken or expired) |
| `interrupt` | `Interrupt` | `match` | No-op if `Alive && dash != nil`; otherwise emits `S1583` for `ready`, removes hook line, clears `hook`/`dash`, snaps pos, sets `ForcedUntil`, removes `352201`/`352601`, calls `endReload` if dead, syncs speed |
| `update` | `Update` | `match` | Loops `eNextCharge` / `spaceNextCharge` with `SkillCooldown(a, 4000, -1)` and emits CD |
| `on_bullet_hit` | `OnBulletHit` | `match` | Restores `5` MP on basic hit when `Alive && SourceGeneration == Generation` |
| `_end_hook` | Inline in `HandleFlight` | `match` | Clears `hook`, removes `352201`, syncs speed |
| `_remove_hook_line` | `removeHookLine` | `match` | Queues `ExpiredBullets` for `dash.bullet` and clears it |
| `_flight` | `HandleFlight` | `diff` | `SetMotion` passed `dir = 0` instead of `8`, causing a duplicate/origin `MoveEvent` before `emitMoveScene` |
| `_event('mikasa_energy')` | `stepEnergy` | `match` | Generation + alive check, recurs every 1000ms, +5 MP |
| `_event('mikasa_dash')` | `stepDash` | `match` | Swept `ActorContact`, applies `dash.power` physical inverse-armor dmg + `352602`, clears hook line + `352601` at end |
| `_event('mikasa_reload')` | Windup callback in `Cast(10)` | `diff` | `SetMotion` passed `dir = 0` instead of `8` (duplicate/origin `MoveEvent`), and `reload` allocated a leaked `*arena.Deadline` on every R cast |
| `cast` (slots `0, 1, 2, 10`) | `Cast` | `diff` | Slot 2 iterated `tgt.Buffs.Values()` instead of `BuffByTemplate(352302, nowMS)`; missing `ENextChargeReducer` (`ReduceENextCharge`) for Guild skill `3300` |
| *(Guild skill 3300)* | `ReduceENextCharge` | `missing-in-go` | `MikasaBehavior` did not implement `arena.ENextChargeReducer`, so Guild skill `3300` fell back to `cd.NextCharge` without updating `t.eNextCharge` |
| *(Interface)* | `HandlesSlot0Cast`, `IsReady` | `extra-in-go` | Required Go `arena.TankActor` capability interfaces |

---

## Go-vs-Python Findings

### High
1. **Missing `arena.ENextChargeReducer` (`ReduceENextCharge`) on `MikasaBehavior`** (`mikasa.go`):
   - Python `server/domain/battle/guild_combat.py:289-292` checks `hasattr(actor, 'e_next_charge')` for Guild skill `3300`, clamps `actor.e_next_charge = max(now, actor.e_next_charge - 10000)`, calls `actor.update(now)`, and emits `_cooldown(1)`.
   - In Go `server-go/internal/domain/arena/guild_combat.go:629-646`, behaviors managing `e_next_charge` must implement `arena.ENextChargeReducer` (`ReduceENextCharge`); otherwise `guild_combat.go` mutates `cd.NextCharge` on `Cooldowns` without updating `t.eNextCharge`, so `MikasaBehavior.Update` ignores the reduction and overwrites it.

2. **Duplicate & malformed `MoveEvent` in E-dash and R-dash via `SetMotion(..., dir=0, ...)`** (`mikasa.go:328, 346` & `mikasa.go:476, 487`):
   - Calling `SetMotion` with `dir = 0` causes `actor.go:645-655` to emit `MoveEvent{Owner, X: startPt.X, Y: startPt.Y, Speed, Direction: 0, Kind: 3}` AND sets `Motion.Direction = 0`. Immediately afterward, `mikasa.go` calls `emitMoveScene(..., Dest, speed, 3)` which emits a second `MoveEvent{Owner, X: Dest.X, Y: Dest.Y, Speed, Direction: 8, Kind: 3}`.
   - Python (`mikasa_actions.py:176,195` and `240,248`) emits a single `MoveEvent` with the destination coordinates, `direction = 8`, and `kind = 3`. Passing `dir = 8` to `SetMotion` suppresses the spurious origin `MoveEvent` and sets `Motion.Direction = 8` (also needed if `SyncSpeed` re-emits the remaining dash segment).

### Medium
3. **`resource()` checks `self.InStasis(nowMS)` instead of `self.NoelBoxID != 0`, and `MikasaBehavior` omits `arena.ResourceProvider` (`AddResource`)** (`mikasa.go:146-162`):
   - Python `mikasa_actions.py:34` checks `if getattr(self, 'noel_box', None): return []`. In Go, `InStasis` also returns true for `DoraTravel != 0` and buff `357402`, erroneously suppressing Mikasa's passive energy regen/MP effects during those states.
   - `MikasaBehavior` also did not implement `AddResource` (`arena.ResourceProvider`), which Athena's shield (`359201` in `actor.go:2696`) calls to refund MP.
   - Fallback `iMp` default in `resource` and `OnSpawn` was `100` instead of Mikasa's XML `150` (`rowInt(self.Stats, "iMp", 150)`).

4. **`t.reload` leaks a newly allocated `*arena.Deadline` into `Arena.Deadlines` on every R cast** (`mikasa.go:44, 478-481`):
   - Python `self.reload = dict(end=now + 4000)` never reads `reload['end']`; it only tests `self.reload` as a boolean flag because `_end_reload` is triggered by `remove_buff(352406)` or death in `interrupt`.
   - In Go, allocating `&arena.Deadline{}` and calling `ar.RegisterDeadline(rel)` on every R cast permanently grows `ar.Deadlines.items`. Replacing `reload *arena.Deadline` with `reload bool` removes the leak cleanly while keeping `ValidateNoUnregisteredTimeFields` satisfied.

### Low
5. **`emitCD` duplicates `CooldownPacket` without `Active` / `max64(0, ...)` guards** (`mikasa.go:132-144`):
   - Simplifying `emitCD` to emit `*t.CooldownPacket(a, slot, 0)` eliminates code duplication and ensures `nextChargeMS` is only populated when `Active` and `>= 0`.
6. **Slot 2 (`352301`) allocates `tgt.Buffs.Values()` slice to read `352302` stacks** (`mikasa.go:428-435`):
   - Using `tgt.BuffByTemplate(352302, nowMS)` avoids slice allocation and directly checks `End.AtMS > nowMS`.

---

## Fixes Applied

1. Added `ReduceENextCharge` implementing `arena.ENextChargeReducer` (`mikasa.go`).
2. Changed `SetMotion(..., 0, 3, ...)` to `SetMotion(..., 8, 3, ...)` and emitted `MoveEvent` directly with `Direction: 8` in `HandleFlight` (`352501` latch) and `Cast(10)` (`mikasa_reload` windup completion) so only the single Python-matching `MoveEvent` (dest, `Direction: 8`, `Kind: 3`) is emitted (`mikasa.go`).
3. Changed `resource()` stasis guard from `self.InStasis(nowMS)` to `self.NoelBoxID != 0`, updated default `iMp` fallback to `150`, and implemented `AddResource` (`arena.ResourceProvider`) (`mikasa.go`).
4. Replaced `reload *arena.Deadline` with `reload bool` to eliminate per-cast `DeadlineRegistry` leaks (`mikasa.go`).
5. Simplified `emitCD` to reuse `CooldownPacket` and replaced `tgt.Buffs.Values()` loop in Space (`352301`) with `tgt.BuffByTemplate(352302, nowMS)` (`mikasa.go`).
6. Expanded `server-go/internal/domain/tanks/mikasa_parity_test.go` with full end-to-end `arena.HandleInput` / `ShiftAll` coverage (passive MP regen + basic hit MP + `NoelBoxID` vs `DoraTravel` + `InverseArmor`, E hook wall/water latch + single `MoveEvent` + dash damage/slow + `352502`/`352504` buffs + Space crit/lifesteal/stacking `352302`, E miss refund/root cleanup, R stun-cast + hostile `iAspect=1` CC cleanse + 150ms windup + shield/CD-on-break + death while shield active, Guild `ReduceENextCharge`, and `ShiftAll` pause/resume).

---

## Shared-File Issues (Deferred to Phase 3)

1. **`server-go/internal/domain/arena/actor.go:3036-3056` (`launchMapAmmoExtra`) & `actor.go:2587` (`Damage`)**:
   - `launchMapAmmoExtra` does not copy `base.InverseArmor` (or `CriticalDisplay`), and `Damage` has no behavior hook for `InverseArmor`, whereas Python `MikasaActions.damage()` enforces `inverse_armor=True` on all `'physical'` damage calls (including map-ammo extra shots).
2. **`server-go/internal/domain/arena/actor.go:717-739` (`Cleanse`)**:
   - `TankActor.Cleanse` has no behavior hook (`OnCleanse`) for tanks like Mikasa whose Python `cleanse()` override also removes hostile `iAspect=1` control buffs (`nEffectType` in `{30, 35, 36, 39, 62, 66}`). Self-casts of Mikasa R use `cleanseAll`, which works, but external cleanses from allies (Athena/Hikari/Doraemon/Angel) or Guild skills miss hostile `iAspect=1` controls on Mikasa.
3. **`server-go/internal/domain/arena/actor.go:3131` vs `battle_runtime.py:574` (`FlightStep` order)**:
   - In `FlightStep`, `t.Behavior.HandleFlight` runs before `a.CheckAbsorbed`, whereas Python checks `_aquaman_absorbs` before calling `_flight`. (Only relevant if Aquaman's absorb shield intersects Mikasa's custom `352501` hook).
4. **`server-go/internal/domain/tanks/kit_helpers.go:52-60` (`emitMoveScene`)**:
   - `emitMoveScene` leaves `MoveEvent.Direction` at `0` instead of `8` (whereas Python `combat_protocol.move_event` always sets `direction=8`). `mikasa.go` bypasses `emitMoveScene` for its two dash `MoveEvent`s to emit `Direction: 8` without modifying `kit_helpers.go`.

---

## Known Python Bugs (ADR-0005)

1. **`mikasa_actions.py:293,304` — E/Space damage snapshots vs `mikasa.go`**: Not a bug, just noted: Python snapshots `iAttack` on hook launch (`self.hook['power']`) and uses `self.combat_stat('iAttack', now)` at Space cast.
2. **`mikasa_actions.py:324-335` + `234-250` — R cleanses twice (on windup start AND on windup completion)**: Python runs `self.cleanse(now)` both when pressing R (`slot == 10`) and again 150ms later in `mikasa_reload`. Ported faithfully in Go.
3. **`mikasa_actions.py:241-245` — `self.reload` set even if `352406` shield is blocked**: If `add_shield(352406, ...)` were rejected (e.g., if `382213` were un-cleansable), `self.reload` would remain set until death because `_end_reload` is only triggered by `remove_buff(352406)` or `interrupt` on death. Ported faithfully in Go.

---

## Skill Description vs Python Discrepancies

1. **`352101` (`红莲意志`) `szBuffDesc`**: XML `szBuffDesc` states `"敌人的护甲和减伤效果会转化为增加伤害的效果"` ("armor and damage-reduction effects are converted into increased damage"), while `szDesc` says `"无视其物理装甲。且敌人物理装甲效果越高，受到的伤害越多。"`. Python (`mikasa_actions.py:45-48`, `combat_math.py:187-193`) only inverts physical armor (`1 + a / (300 + a)`), not damage-reduction buffs.
2. **`352201` (`弹射勾爪`) wall/building targeting**: XML states `"命中墙壁或建筑后"` ("after hitting a wall or building"). Python (`mikasa_actions.py:164-165`) latches on static map walls (`wall_contact`) and temporary water walls (`water_rects`), not dynamic `map_object` building actors.
3. **`352201` (`弹射勾爪`) 50% skill damage reduction trigger**: XML `szDesc` phrasing (`"勾爪命中墙壁或建筑后的1秒内，使用【空格-回旋斩击】将获得暴击伤害，并在2秒内减少受到的技能伤害50%"`) can read as conditional on using Space, whereas `szDesc2` (`"飞向该位置...自身获得减伤效果"`) and Python (`mikasa_actions.py:188-189`) apply `352504` (`-50%` skill damage taken for 2s) immediately upon hook latch.
4. **`352301` (`回旋斩击`) building damage penalty**: XML states `"对建筑造成的伤害降低25%"` ("damage dealt to buildings reduced by 25%"). Python (`mikasa_actions.py:305-322`) has no 25% building damage reduction on `352301`.
5. **`352405` (`极速填充`) buff description vs effect**: XML `BuffTemplate_table.xml` row `352405` has `szBuffDesc="免疫所有的控制和位移效果且受到伤害降低25%"` (and `352401` `szDesc2` mentions `"受到技能伤害降低效果"`), while its actual XML stats (`nEffectType=201, nTypeParam=11, fEffectValA=0.25`) only grant `+25%` move speed. Neither Python nor Go grants 25% damage reduction during R (R grants `352404` CC-immunity, `352405` +25% speed, and `352406` 25% max-HP shield).
