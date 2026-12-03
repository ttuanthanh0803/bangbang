# Tank Parity Review v2 — Saitama (`tank_saitama`, `10000102`)

- **Tank ID**: `10000102` (`Saitama`)
- **Python Oracle**: `server/domain/actions/saitama_actions.py` (`SaitamaActions`)
- **Go Implementation**: `server-go/internal/domain/tanks/saitama.go` (`SaitamaBehavior`)
- **Go Tests**: `server-go/internal/domain/tanks/saitama_parity_test.go`
- **XML Reference**: `TankBaseTemplate_table.xml` (`10000102`), `SkillTemplate_table.xml` (`377100`, `377101`, `377201`, `377211`, `377301`, `377311`, `377331`, `377401`), `BuffTemplate_table.xml` (`377101..377103`, `377111..377128`, `377141`, `377202`, `377212`, `377303`, `377311`, `377321..377325`, `377332`, `377403`), `EffectTemplate_table.xml`

---

## 1. Function Parity Table

| Python (`SaitamaActions`) | Go (`SaitamaBehavior`) | Status (pre-fix) | Notes |
|---|---|---|---|
| `__init__` | `NewSaitamaBehavior`, `Init` | `match` | Registers `procClocks[0..1]`; initializes `received = 0`. |
| `_resource` | `resource` (+ `AddResource`) | `diff` | Go checked `InStasis` instead of `NoelBoxID != 0`; `SaitamaBehavior` did not implement `arena.ResourceProvider` (`AddResource`). |
| `_cooldown` | `CooldownPacket`, `emitCD` | `diff` | `emitCD` returned early when `a.ActiveCaster == self`, suppressing `1572 (377301)` and `1579 (377311)` on Space charge, `1579 (377301)` on Space manual recast, and `1579` during `Update()`/`Interrupt()`. |
| `on_spawn` | `OnSpawn` | `diff` | Go did not set `self.MaxMP`; initialized `Cooldowns` by iterating `saitamaSlots` map (`range map`). |
| `_speed` | `SpeedOverride` | `match` | Returns `0, true` when `t.ready != nil`. |
| `blocked` | `Blocked` | `match` | Blocks when `t.ready != nil || t.dash != nil`, while allowing `action == "skill:2"` during Space charge. |
| `cc_immune` | `CCImmune` | `match` | Immune (including slows) when `t.serious != nil` or charging slot 2. |
| `_stack` | `stack` | `diff` | Guarded `RemoveBuffByTemplate` with `HasBuff` (misses same-tick expired buffs still in `Buffs`). |
| `damage` | `deal`, `HandleFlight` -> `OnDamageDealt` | `diff` | `HandleFlight` intercepted `377100` with `piercingStep` + `deal`, dropping `Lifesteal`, `Reflected`, `AttackerAP`, `InverseArmor`, `BulletID`, `ProjectileTargetable`, and missing non-projectile/extra-shot `Self.Damage` calls; `deal` hardcoded `SkillID: 377100` for all skills. |
| `on_damage` | `OnDamage` | `diff` | Used `apd.BaseContext.WithPrecision(28)` instead of `a.DecCtx` (`prec=60`). |
| `_clear_charge` | `clearCharge` | `match` | Removes `CHARGE_BUFFS`, calls `emitCD(a, self, 2, true)` and `SyncSpeed`. |
| `interrupt` | `Interrupt` | `diff` | Used `ForcedUntil.Clear()` instead of `ForcedUntil.Set(nowMS)`; `clearCharge` suppressed `1579` when called via `Update` (`ActiveCaster == self`). |
| `update` | `Update` | `match` | Interrupts non-Space `ready` when sealed. |
| `_push` | `push` | `diff` | Used mutating `StopPosition` before `Interrupt` instead of pure `PeekStopPosition`; passed `dir=0` to `SetMotion` (emitting duplicate `MoveEvent`); passed raw `endMS int64` to `stepWall`. |
| `_release` | `release` | `diff` | Filtered targets with `IsUntargetable` instead of `!IsAreaTargetable`; converted `1.0 + frac` in float64 before Decimal; hardcoded `SkillID: 377100`. |
| `_event('saitama_energy')` | `stepEnergy` | `match` | 3000ms loop guarded by `cur.Alive && cur.Generation == gen`, grants +10 MP. |
| `_event('saitama_heal')` | `stepHeal` | `diff` | Guarded `RemoveBuffByTemplate` with `HasBuff` at `idx == 6`. |
| `_event('saitama_wall')` | `stepWall` | `diff` | Raw `endMS int64` not shifted on `ShiftAll`; missing `accept_water_reclip` (shared `actor.go`/`thuytinh.go` gap); didn't pass `SkipPassive: cur.Generation != srcGen`. |
| `_event('saitama_release')` | `Cast` callback -> `release` | `match` | Calls `release` at `now + 3000`. |
| `_event('saitama_ready')` | `Cast` callback | `diff` | E dash and R pull passed `dir=0` to `SetMotion` (duplicate `MoveEvent`); R cone filtered with `IsUntargetable` instead of `!IsAreaTargetable`. |
| `_event('saitama_dash')` | `stepDash` | `diff` | Impact AoE filtered with `IsUntargetable` instead of `!IsAreaTargetable`; hardcoded `SkillID: 377100`. |
| `cast` | `Cast` | `diff` | `emitCD` suppressed `1572`/`1579` for slot 2; missing `HandlesSlot0Cast` check? (`HandlesSlot0Cast` is `true`, `match`). |
| *(none)* | `HandlesSlot0Cast`, `IsReady` | `extra-in-go` | Required `arena` behavior capability methods (`actor.go:218`, `3558`). |

---

## 2. Go-vs-Python Findings (by Severity)

### Critical
1. **`HandleFlight` intercepts `377100` with `piercingStep` instead of standard `TankActor.FlightStep` + `OnDamageDealt`** (`saitama.go:202-239`)
   - Python `SaitamaActions` uses `TankActions._flight` and hooks `SaitamaActions.damage(...)` around `super().damage(...)`.
   - Go's `HandleFlight` hijacked `377100` into `piercingStep` + `deal`, dropping `proj.Lifesteal` (including crystal vamp), `proj.Reflected`, `proj.AttackerAP` (launch snapshot), `proj.InverseArmor`, `proj.BulletID`, `proj.School`, and `ProjectileTargetable` / homing / `OnFlight`. It also bypassed Saitama's passive (+5 MP on basic, 150ms/500ms proc clock stacks/Serious MP) for any non-projectile or non-`deal` damage path.
   - `deal` also hardcoded `SkillID: 377100` for Space (`377301`), Space wall (`377331`), E (`377211`), and R (`377401`).

### High
2. **AoE target filtering uses `IsUntargetable` instead of `IsAreaTargetable`** (`saitama.go:366, 411, 504`)
   - Python uses `enemies(self, area=True)` (`a.is_area_targetable()`) in `_release` (Space cone), `saitama_dash` (E 144px AoE), and `saitama_ready` (R cone). Go used `tgt.IsUntargetable(...)`, wrongly excluding actors that are untargetable to direct attacks yet area-targetable (e.g., `AreaWhileUntargetableProvider`).
3. **`emitCD` suppresses `1572` / `1579` cooldown packets for Space charge, Space manual recast, and `Update` interrupts** (`saitama.go:73-84, 260, 447, 472`)
   - `if a.ActiveCaster == self { return }` prevented `1572 (377301)` + `1579 (377311)` on Space charge, prevented `1579 (377301)` on manual Space recast, and prevented `1579` when `Update()` (`Arena.Step`, where `ActiveCaster == self` and `DamageContextID == 0`) interrupts an E/R windup.
4. **`SetMotion` called with `dir=0` instead of `dir=8`, emitting phantom duplicate `MoveEvent` packets** (`saitama.go:317, 489, 520`)
   - `TankActor.SetMotion` emits a `MoveEvent` with `Start` coordinates whenever `dir != 8`, and `saitama.go` immediately calls `emitMoveScene` with `Dest` coordinates (`dir=8`), producing two conflicting move events per dash/push/pull instead of one.
5. **`push` mutates target motion via `StopPosition` before `Interrupt`** (`saitama.go:299`)
   - Python uses pure query `target.stop_position(now)` and only clears `target.motion` before `interrupt` if `start != current`. Go used `tgt.StopPosition`, clearing `tgt.Motion` unconditionally before `tgt.Behavior.Interrupt`.
6. **`stepWall` uses raw `endMS int64` instead of registered `arena.Deadline` (breaks on `ShiftAll`)** (`saitama.go:326-349`)
   - During pause/resume (`ShiftAll`), `dueMS` shifts by `deltaMS` while captured `endMS` stays unshifted, cutting off wall-collision checks early.
7. **`stepWall` passes `self.Generation != srcGen` into `Damage` without `SkipPassive: true`** (`saitama.go:346`)
   - Python line 235 calls `super().damage` when `self.generation != cast['source_generation']`. Passing `SkipPassive: cur.Generation != srcGen` keeps `OnDamageDealt` from running if Saitama died and respawned before wall impact.

### Medium
8. **`resource` checks `InStasis(nowMS)` instead of `NoelBoxID != 0`** (`saitama.go:87`)
   - Python `_resource` only checks `getattr(self, 'noel_box', None)`. Checking `InStasis` also blocks MP regen/spend during `DoraTravel` or buff `357402`.
9. **`OnSpawn` leaves `self.MaxMP == 0` and `SaitamaBehavior` lacks `AddResource`** (`saitama.go:105`)
   - Other subsystems (`entry_snapshot.go`, `medusa.go`, `naruto.go`, `actor.go` Athena shield refund via `ResourceProvider`) expect `self.MaxMP` to be populated and `AddResource` to be implemented.

### Low
10. **`OnDamage` uses `apd.BaseContext.WithPrecision(28)` instead of `a.DecCtx` (prec=60)** (`saitama.go:249`).
11. **`release` power multiplies `1.0 + frac` in `float64` before converting to Decimal** (`saitama.go:359-360`) instead of `1 + D(str(frac))`.
12. **`OnSpawn` iterates `saitamaSlots` map (`range map`) when seeding `Cooldowns`** (`saitama.go:112`).
13. **`stack` and `stepHeal` gate `RemoveBuffByTemplate` behind `HasBuff`** (`saitama.go:164, 193`), missing buffs expiring at `== nowMS` on the same tick.
14. **`Interrupt` calls `ForcedUntil.Clear()` instead of `ForcedUntil.Set(nowMS)`** (`saitama.go:277`).

---

## 3. Fixes Applied (in `server-go/internal/domain/tanks/saitama.go`)

- Removed `HandleFlight` so `377100` uses `TankActor.FlightStep` natively (preserving `AttackerAP`, `Lifesteal`, `Reflected`, `InverseArmor`, `BulletID`, `ProjectileTargetable`, guild/map ammo shots).
- Implemented `OnDamageDealt` for Saitama's passive (+5 MP on basic, 150ms/500ms proc clocks for +1 stack or +10 MP in Serious Mode, honoring `CurrentFlight.SourceGeneration == self.Generation` and `!opts.SkipPassive`).
- Updated `deal` to accept explicit `skillID` and `skipPassive`, removing hardcoded `377100`.
- Fixed AoE target filters in `release`, `stepDash`, and R `Cast` callback to `!tgt.IsAreaTargetable(a, nowMS)`.
- Fixed `emitCD` + `CooldownPacket` (`suppressCastCD`) so `1572 (377301)` and `1579 (377311)` emit on Space charge, `1579 (377301)` emits on manual Space recast and `Update()`/`Interrupt()`, and non-slot-2 casts emit a single `1572` without duplicates.
- Changed `SetMotion` direction argument from `0` to `8` in `push`, E `Cast` callback, and R `Cast` callback.
- Changed `push` to use `tgt.PeekStopPosition(a, nowMS)` instead of mutating `StopPosition`.
- Wrapped `stepWall` deadline in `saitamaWallCast{end arena.Deadline}` registered with `a.RegisterDeadline(&w.end)` for `ShiftAll` safety, and passed `SkipPassive: cur.Generation != srcGen`.
- Changed `resource` stasis guard to `self.NoelBoxID != 0` and implemented `AddResource` (`arena.ResourceProvider`).
- Set `self.MaxMP = rowInt(self.Stats, "iMp", 100)` and `self.MP = self.MaxMP` in `OnSpawn`, and iterated `[]int{0, 1, 2, 10}` deterministically.
- Switched `OnDamage` `QuoInteger` to `apd.BaseContext.WithPrecision(pycompat.DefaultDecimalPrecision)` (`prec=60`), `release` power to `1 + D(str(frac))`, `stack`/`stepHeal` buff removal to unconditional `RemoveBuffByTemplate`, and `Interrupt` `ForcedUntil.Set(nowMS)`.

---

## 4. Shared-File Issues (Deferred to Phase 3)

1. **`accept_water_reclip` missing in `arena/actor.go` & `tanks/thuytinh.go`** (`saitama_actions.py:224`):
   - `TankActor` in `server-go/internal/domain/arena/actor.go` and `createWall` in `server-go/internal/domain/tanks/thuytinh.go` do not record `water_motion_reclip` metadata when ThuyTinh's water wall clips an active `kind=1` displacement. Consequently, `stepWall` cannot detect a ThuyTinh water-wall reclip on a pushed target (`tgt.Motion != mRef` removes `377303` without dealing wall damage or stun).
2. **`server-go/internal/domain/bots/profiles.go:343-344` checks non-existent buff `377301`**:
   - `case 10000102:` (mislabelled `// Thor`, swapped with `10000094 // Saitama`) checks `actor.HasBuff(377301, nowMS)`, whereas Saitama has `CHARGE_BUFFS` (`377321..377325`) during Space charge (`bot_ai13.py:50` checks `actor.ready and actor.ready['slot'] == 2`). Bots piloting Saitama will never recast Space early.
3. **`server-go/internal/domain/arena/actor.go:3549` does not remove buff `30105` after cast**:
   - `tank_actions.py:1912-1913` removes `30105` when `cast_packets` is non-empty; `actor.go:3549` only removes `358902` and `510501`.

---

## 5. Known Python Bugs (ADR-0005)

1. **`_resource` checks `noel_box` instead of `in_stasis()`** (`saitama_actions.py:32`): non-NoelBox stasis (buff `357402`, Doraemon travel) does not suppress energy regen or MP changes. Preserved faithfully in Go (`self.NoelBoxID != 0`).
2. **`on_damage` consumes `received` thresholds even during Serious Mode** (`saitama_actions.py:104-108` + `71`): HP loss during Serious Mode advances `received` and subtracts `count * 0.05 * max_hp` steps even though `_stack` discards the stacks while `serious` is active. Preserved faithfully in Go.
3. **`saitama_wall` uses `super().damage` when `self.generation != cast['source_generation']` but still calls `self._buff(377332, ...)`** (`saitama_actions.py:234-238`): if Saitama dies and respawns before a Space push finishes, wall damage skips passive procs while still stunning the target. Preserved faithfully in Go.
4. **`interrupt` calls `_clear_charge` (emitting slot 2 cooldown packet) even when E or R windup is interrupted** (`saitama_actions.py:123`). Preserved faithfully in Go.

---

## 6. Skill Description vs Python Discrepancies

1. **Space (`377301`, `认真殴打`) — Building damage**:
   - XML `szDesc` states `无法对建筑造成伤害` ("Cannot damage buildings"), whereas Python (`enemies(self, area=True)`) does not exclude enemy buildings/map objects (`map_object` / `base` / `turret`).
2. **Space (`377301` vs Buff `377321`/`377325`) — Damage reduction text**:
   - XML `BuffTemplate_table.xml` [377321] `szBuffDesc` says `受到伤害降低75%` (75%), whereas `SkillTemplate_table.xml` [377301] `szDesc` and `BuffTemplate_table.xml` [377325] (`fEffectValA=0.5`) and Python/Go implement 50% damage reduction.
3. **E (`377201`, `认真头槌`) — Dash distance**:
   - XML `szDesc` says `向指定地点冲刺` ("dash toward specified location"), while Python (`aimed(..., 480, fixed=True)`) and Go always dash a fixed `480px` (clipped by obstacles/bounds) in the aimed direction.
4. **R (`377401`, `认真掀桌`) — Pull destination**:
   - XML `szDesc` says `使其滑至中心（释放技能时鼠标指定位置）` ("slide to center (cursor position)"), whereas Python (`aimed(origin, aimed(start, dest, 360), 120)`) and Go pull targets up to `120px` toward the clamped `360px` aim point.
5. **R (`377401`) Serious Mode heal rate wording**:
   - XML `SkillTemplate_table.xml` [377401] says `每秒恢复已失去生命值的10%` (10%/s), while `BuffTemplate_table.xml` [377121] `szBuffDesc` says `每秒恢复失去生命值的5%` (5%) and [377126] has `iCoolTime=500, fFixParam=0.05` (5% every 500ms = 10%/s). Python & Go heal 5% of missing HP every 500ms.
6. **Buff `377127` vs `377128` XML names**:
   - `BuffTemplate_table.xml` labels `377127` (`nTypeParam=6, iCoolTime=500`) as `普通攻击` and `377128` (`nTypeParam=13, iCoolTime=150`) as `技能攻击` (swapped), whereas Python & Go consistently use 150ms for basic attacks and 500ms for skill damage.
