# Tank Parity Review: `minion` (`10000060`, `MinionActions`)

- **Python Oracle**: `server/domain/actions/minion_actions.py` (plus `HuluTurret` in `server/domain/actions/hulu_actions.py`, `server/domain/battle/tank_actions.py`, `server/domain/battle/borrowed_e.py`, `server/domain/bots/bot_ai.py`)
- **Go Implementation**: `server-go/internal/domain/tanks/minion.go`
- **Go Tests**: `server-go/internal/domain/tanks/minion_parity_test.go`
- **XML Reference**: `TankBaseTemplate_table.xml` (`10000060`), `SkillTemplate_table.xml` (`335100`, `335101`, `335121`, `335201`, `335211`, `335301`, `335311`, `335401`), `BuffTemplate_table.xml` (`335101`, `335103`, `335111`, `335113`, `335212`, `335221`, `335311`–`335315`, `335321`, `335402`)

---

## 1. Function Parity Table

| Python Symbol | Go Symbol | Status | Notes |
|---|---|---|---|
| `SLOTS` | `minionSlots` | `match` | `{0: 335100, 1: 335201, 2: 335301, 10: 335401}` |
| `MinionActions.__init__` | `NewMinionBehavior` | `diff` | Missing `SetBorrowedMode`, `devices` map/slice, `registered` flag, and `minionTurretMarkKey` missing `ownerGen`. |
| `MinionActions._cooldown` | `MinionBehavior.CooldownPacket`, `emitCD` | `match` | `<IBbQQI` (26B), slot 1 reports `eCount` and `eNextCharge`. |
| `MinionActions._resource` | `MinionBehavior.resource` | `match` | Clamps `[0, 100]`, suppressed in stasis, emits `SceneUpdate.MP`. |
| `MinionActions.on_spawn` | `MinionBehavior.OnSpawn` | `diff` | `syncCooldownSlots` iterates `minionSlots` map; should use ordered slice `[0, 1, 2, 10]`. |
| `MinionActions.blocked` | `MinionBehavior.Blocked` | `match` | `t.ready != nil \|\| t.BaseBehavior.Blocked(...)` |
| `MinionActions._speed` | `MinionBehavior.SpeedOverride` | `match` | Returns `0, true` when `t.ready != nil`. |
| `MinionActions.interrupt` | `MinionBehavior.Interrupt` | `match` | Clears `ready`, sets slot 10 CD to `now + SkillCooldown(3000, 10)`, emits `S1583`, `S1572`, `SyncSpeed`. |
| `MinionActions.update` | `MinionBehavior.Update` | `diff` | `turretMarks` used raw `endMS int64` (unshifted on `ShiftAll`); `eNextCharge` loop should match Python's `while` guard. |
| `MinionActions.damage` | `MinionBehavior.DamageBonus` | `match` | `+25%` (`1.25`) on `Basic` when target has buff `335311` sourced by `self.ID`. |
| `MinionActions.drop_component` | `MinionBehavior.dropComponent` | `diff` | Missing `t.borrowed` suppression (`borrowed_e_rules.py` disables `drop_component`). |
| `MinionActions._pickup` | `MinionBehavior.stepPickup`, `decayShield` | `diff` | Missing `t.syncECharge(cur)` before `emitCD(1)`; `decayShield` summed all shields without checking `ExpiresMS > nowMS` (`ActiveShieldCeil`). |
| `MinionActions._device_area` | `MinionBehavior.deviceArea` | `match` | `d <= 240` -> `335311, 335312`; `240 <= d <= 264` -> `335313, 335314`; self within `264` -> `335315`. |
| `MinionActions._event` (`minion_energy`, `minion_laser`, `minion_pickup`, `minion_shield`, `minion_device_start`, `minion_device_tick`) | `stepEnergy`, `Cast` closures, `stepPickup`, `decayShield`, `stepDevice` | `diff` | 1) `stepDevice` captured raw `endMS int64` (broken on `ShiftAll`); 2) `20007` device object emitted `hp=0, maxHP=0, buffCount=0` instead of `hp=1, maxHP=1, buffCount=1` (`335321`, caster `3000`). |
| `MinionActions.cast` | `MinionBehavior.Cast` | `diff` | 1) Slot 1 emitted duplicate `S1572` when called via `HandleInput` (`executeCast`); 2) `SpawnSummon` passed `rowInt(Stats, "nLevel", 1)` instead of `self.TankLevel` and omitted `Name: "Minion"`. |
| `MinionTurret.snapshot` / `on_spawn` (incl. `HuluTurret` immobility) | `minionTurretBehavior.OnSpawn`, `PositionOverride`, `RejectBuff` | `diff` | Missing `NPCTemplateID = 20006`, missing `S1556` spawn packet, missing `PositionOverride` (immobility), missing `RejectBuff(50353)`, missing `LastInterval = 1000`. |
| `MinionTurret.commit_hp` | `minionTurretBehavior.OnDeath` | `diff` | Wrongly gated `dropComponent` on `owner.Generation == m.ownerGen` (Python `owner_executor` drops component regardless of owner respawn, and `item.generation` blocks pickup). |
| `MinionTurret.damage` | `minionTurretBehavior.DamageBonus`, `OnBulletHit` | `diff` | Wrongly gated on `owner.Generation == m.ownerGen`; `turretMarks` key omitted `m.ownerGen`. |
| `MinionTurret.taunt_attack` | *(missing)* | `missing-in-go` | `minionTurretBehavior` did not implement `TauntAttack(a, target, nowMS)` for Wolf taunt parity. |
| `MinionTurret._event` (`minion_turret_tick`) | `minionTurretBehavior.stepTick` | `diff` | Missing `MapObject` exclusion, `MapActorRect` wall exclusion, Map 1 / Map 40 `VisibleFrom` + `TeamVisible` bush check, and `TauntAttack` delegation. |
| *(Go-only)* | `MinionBehavior.ShiftDeadlines` | `missing-in-go` | Required so `ShiftAll` shifts `turretMarks`, `devices`, `components`, and unspawned borrowed `eNextCharge`. |

---

## 2. Go-vs-Python Findings

### Critical / High
1. **[High] Missing `S1556` `20006` turret snapshot, `NPCTemplateID`, immobility (`PositionOverride`), and `50353` rejection on `MinionTurret`** (`minion.go:411-424, 475-485` vs `minion_actions.py:286-288, 300-340` & `hulu_actions.py:178-219`):
   - `minionTurretBehavior.OnSpawn` never sets `self.NPCTemplateID = 20006`, never emits `S1556` (`EncodeSpawnObject` with `20006`, `hpCeil`, `camp`, `maxHPCeil`, `ownerID`), never sets `LastInterval = 1000`, and omits `PositionOverride` (allowing displacement pulls/pushes) and `RejectBuff(50353)` (allowing `SyncSpeed` to attach `50353`). Also `SpawnSummon` used `rowInt(self.Stats, "nLevel", 1)` instead of `self.TankLevel` and omitted `Name: "Minion"`.
2. **[High] `20007` Explosive Device `S1556` missing `hp=1, maxHP=1, buffCount=1` and `335321` buff** (`minion.go:440` vs `minion_actions.py:196-202`):
   - `ar.AddObjectWithType(5, 20007, ...)` emits a 35-byte `S1556` with `hp=0, maxHP=0, buffCount=0`, missing the `335321` self-visual/audio buff (`buff_smzz.swf` / `xiaohuangmeng_k_02.mp3`) that `skin_effects.go:321` also expects (`template == 20007 && u32(pos) == 335321 && caster == 3000`).
3. **[High] `Arena.ShiftAll` broken for Skill 2 active device (`stepDevice` `endMS`), `turretMarks.endMS`, and borrowed `eNextCharge`** (`minion.go:28-31, 447-463` vs `arena/deadline.go`):
   - `stepDevice` captured `endMS int64` as a raw closure parameter, so `ShiftAll` shifted `dueMS` without shifting `endMS`, causing the device to expire on the very next 100ms tick after pause/resume.
   - `minionTurretMark.endMS` was a raw `int64` instead of `arena.Deadline`, so `ShiftAll` expired all turret marks early.
   - `MinionBehavior` lacked `ShiftDeadlines(deltaMS int64)`.
4. **[High] Missing `TauntAttack` on `minionTurretBehavior` for Wolf (`10000040`) taunt parity** (`minion.go:539-580` vs `minion_actions.py:361-386` & `wolf.go:423-424`):
   - `minionTurretBehavior` did not implement `TauntAttack(a *arena.Arena, target *arena.TankActor, nowMS int64)`, so Wolf's taunt could never force a Minion turret to fire `335211`.

### Medium
5. **[Medium] `MinionTurret` wrongly gated on `owner.Generation == m.ownerGen` and `turretMarks` key omitted `ownerGen`** (`minion.go:491, 502, 505, 587, 588` vs `minion_actions.py:322-358`):
   - Python's `owner_executor(self.arena, self.info)` resolves the owner actor even after owner death/respawn; a surviving turret continues to deal stacked mark damage, apply `335212` stacks, and drop (unpickable, old-generation) components on death. Meanwhile `turret_marks` is keyed by `(owner_generation, target.id, target.generation)` so marks from an old owner life don't mix with turrets from a new owner life.
6. **[Medium] Duplicate `S1572` cooldown packet emitted on Skill 1 (`C503`)** (`minion.go:345-347, 399` vs `minion_actions.py:297` & `actor.go:3543`):
   - `Cast` called `t.emitCD(a, self, 1)` at line 399 even when `a.ActiveCaster == self`, and `executeCast` immediately emitted `CooldownPacket(a, t, 1, nowMS)` again, producing 2 `S1572` packets instead of 1.
7. **[Medium] `stepTick` visibility / target filtering incomplete vs Python `observable || team_visible`** (`minion.go:542-562` vs `minion_actions.py:401-408`):
   - Missing `MapObject` exclusion (unless `IsMapTurret` or `energy_barrier`), `MapActorRect` wall exclusion on `WallContact`, and Map 1 / Map 40 `VisibleFrom` + `TeamVisible` bush concealment check.
8. **[Medium] `stepPickup` stale `Cooldowns[1].NextCharge` and `decayShield` summing expired shields** (`minion.go:246-250, 286-291` vs `minion_actions.py:101-104, 187`):
   - `stepPickup` reduced `t.eNextCharge` without calling `t.syncECharge(cur)` before `t.emitCD`.
   - `decayShield` summed all `self.Shields` without checking `ExpiresMS > nowMS` instead of using `self.ActiveShieldCeil(nowMS)`.
9. **[Medium] Missing `SetBorrowedMode(bool)` for Kakashi borrowed-E isolation** (`minion.go` vs `borrowed_e_rules.py:255` & `kakashi.go:1123`):
   - `MinionBehavior` did not implement `SetBorrowedMode`, so `dropComponent` and host slot 1 cooldown overwrites would not be suppressed when Kakashi borrows Minion's E.

### Low
10. **[Low] `syncCooldownSlots` iterates `minionSlots` map in non-deterministic order & `Update` `eNextCharge` loop guard** (`minion.go:85, 197-208`):
    - Use ordered slice `[]int{0, 1, 2, 10}` in `syncCooldownSlots`; use Python's `while eNextCharge.Active && eNextCharge.AtMS <= nowMS` guard in `Update`.

---

## 3. Fixes Applied
*(To be completed in `minion.go` and `minion_parity_test.go` after writing this report.)*
- Added `registered`, `borrowed`, `devices`, and `minionTurretMarkKey{ownerGen, targetID, targetGen}` + `end arena.Deadline` on `minionTurretMark`, and implemented `SetBorrowedMode` and `ShiftDeadlines` on `MinionBehavior`.
- Emitted the exact 48-byte `S1556` for `20007` (`hp=1, maxHP=1, buffCount=1, 335321, buffID, 1, 3000`) and emitted `Removed` on expiry; tracked active device lifetimes via `minionDeviceState.end` (`arena.Deadline`).
- Fixed `Cast` slot 1 duplicate `S1572` emission and passed `self.TankLevel` + `Name: "Minion"` to `SpawnSummon`.
- Fixed `stepPickup` (`t.syncECharge(cur)`) and `decayShield` (`self.ActiveShieldCeil(nowMS)`).
- Updated `minionTurretBehavior` to set `NPCTemplateID = 20006`, `LastSpeed = 0`, `LastInterval = 1000`, emit `S1556` in `OnSpawn`, implement `PositionOverride`, `RejectBuff(50353)`, and `TauntAttack`, remove `owner.Generation == m.ownerGen` gates, key `turretMarks` by `(ownerGen, targetID, targetGen)`, and match `observable || team_visible` in `stepTick`.

---

## 4. Shared-File Issues (Deferred)
- `server-go/internal/domain/arena/arena.go`: `AddObjectWithType` always emits a 35-byte `S1556` with `hp=0, maxHP=0, buffCount=0` and provides no helper to register an `a.objects` entry with custom HP/buffs (`20007` device with `hp=1, maxHP=1, 335321`). Worked around locally inside `minion.go` via `ar.NewObjectID` + direct `S1556` emission and `ar.QueueSceneUpdate().Removed`.

---

## 5. Known Python Bugs (ADR-0005)
- `minion_actions.py:198`: `struct.pack('<IIBI', 335321, buff, 1, 3000)` passes `3000` (duration ms) in the 4th `<I` field (`casterId` slot in S1556's buff struct). Ported faithfully in Go (`skin_effects.go:321` explicitly expects `caster == 3000` for `20007` + `335321`).
- `minion_actions.py:122`: `_device_area` checks `if distance <= 240` and `if 240 <= distance <= 264` (inclusive on `240`), so a target at `distance == 240` receives all 4 buffs (`335311, 335312, 335313, 335314`). Preserved identically in Go.

---

## 6. Skill Description vs Python Discrepancies
1. **Passive (`335101`) vs R (`335401`)**:
   - `SkillTemplate[335401]` (`szDesc`) states allied teammates or summoned turrets drop components on death that allies or self can pick up, reducing all skill CDs by `10%`, restoring `10` energy, and granting a decaying shield (`100%` HP/ATK, half amount/duration for allies). `SkillTemplate[335101]` (`szDesc2`) states `5` seconds CD reduction (`szDesc` says `4` seconds, owner-only).
   - **Python oracle** (`minion_actions.py`): Components drop only from Minion's own turret and Space/E explosive device (`20007`), are owner-only (`self.generation == item['generation']`), reduce slot `2`, `10`, and `e_next_charge` by a flat `4000ms` (`4s`), restore `10` energy, and grant Minion shield `335103` equal to `1.0 * iAttack` (not `10%` of `max_hp` as `BuffTemplate[335103].szBuffDesc` says), decaying `0.1 * iAttack` per second for 4 ticks.
2. **Skill 1 / E (`335201` Gelu Paor!)**:
   - `SkillTemplate[335201]` states `iStackCount=3` ("最多积攒3次"), turret HP = `100%` of Minion's HP, and `BuffTemplate[335221]` says `-125 HP/s for 7s`.
   - **Python oracle** (`minion_actions.py`): `e_count` starts at `2` and caps at `2`; turret HP is `0.6 * self.max_hp` (`60%`); turret loses `0.05 * self.max_hp` per second for 20 ticks (`20s` max lifetime).
3. **Skill 2 / Space (`335301` BEE DO BEE DO!)**:
   - `SkillTemplate[335301]` states damage to buildings is reduced by `50%` ("对建筑造成的伤害降低50%").
   - **Python oracle** (`minion_actions.py`): No `50%` building damage reduction is applied on the `3.98 * iAttack` detonation. Also `335311`/`335312` (`+25%` basic damage) apply inside `distance <= 240`, whereas `335313`/`335314` (`-75%` move/attack speed for 3s) apply only on the ring `240 <= distance <= 264`.
