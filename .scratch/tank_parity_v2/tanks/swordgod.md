# Parity Review Report: `swordgod` (tank_swordgod / 10000081 / SwordGodActions)

- **Tank ID**: `10000081` (`Kiếm Thần`)
- **Python Oracle**: [`server/domain/actions/swordgod_actions.py`](file:///opt/project/BangBang_Offline/server/domain/actions/swordgod_actions.py)
- **Go Implementation**: [`server-go/internal/domain/tanks/swordgod.go`](file:///opt/project/BangBang_Offline/server-go/internal/domain/tanks/swordgod.go)
- **Go Tests**: [`server-go/internal/domain/tanks/swordgod_parity_test.go`](file:///opt/project/BangBang_Offline/server-go/internal/domain/tanks/swordgod_parity_test.go)
- **Skill/Buff XML**: `TankBaseTemplate_table.xml` (`10000081`), `SkillTemplate_table.xml` (`355100`, `355101`, `355201`, `355301`, `355401`), `BuffTemplate_table.xml` (`355104`–`355406`)

---

## 1. Function Parity Table

| Python Symbol | Go Symbol | Status | Notes |
|---|---|---|---|
| `SLOTS` | `swordGodSlots` | `match` | `{0: 355100, 1: 355201, 2: 355301, 10: 355401}` |
| `SwordGodActions.__init__` | `NewSwordGodBehavior` | `match` | Initializes `eCount = 3`, `emittedCastCDSlot = -1` |
| `SwordGodActions._cooldown` | `CooldownPacket`, `emitCD` | `diff` | Go double-emits `S1572` inside `executeCast`, does not guard `t.borrowed`, and `syncECharge` mutates host slot 1 in borrowed mode |
| `SwordGodActions._resource` | `resource`, `AddResource` | `diff` | Go checked `InStasis(nowMS)` instead of `NoelBoxID != 0`, and lacked `arena.ResourceProvider` (`AddResource`) |
| `SwordGodActions.on_spawn` | `OnSpawn` | `diff` | Missing `t.borrowed` guard and `t.registered` tracking against `ShiftAll` double-shift |
| `SwordGodActions._speed` | `Speed` | `diff` | Missing explicit `if t.borrowed` guard |
| `SwordGodActions.cleanse` | `cleanseAll` | `diff` | Missing `b.EffectType` fallback when XML row absent |
| `SwordGodActions.interrupt` | `Interrupt` | `match` | Clears `t.ready = nil` |
| `SwordGodActions.update` | `Update` | `diff` | Missing `if t.borrowed { self.SyncSpeed(a, nowMS); return }` (`borrowed_e_rules.py:278`), causing walking MP gain/wipe on Kakashi |
| `SwordGodActions._blade` | `HandleFlight` (callback) | `diff` | Checked `target.IsNPC` instead of full `npc_template` equivalent (`IsNPC \|\| NPCTemplateID != 0 \|\| IsSummon \|\| IsMapObject \|\| IsRobo \|\| IsBase`) |
| `SwordGodActions._flight` | `HandleFlight` | `match` | Dispatches `355201` via `piercingStep(..., pierce=false, radius=36)` |
| `SwordGodActions._event('sword_aura')` | `stepAura` | `match` | 1000ms loop checking untargetable-filtered enemy within 360px, updates `nearby` and calls `SyncSpeed` |
| `SwordGodActions._event('sword_refund')` | `stepRefund` | `match` | 5 ticks x +5 MP at 300ms intervals gated on `Alive`, `Generation`, `BuffVersion(355204)` |
| `SwordGodActions._event('sword_fire')` | `Cast(1)` queued callback | `diff` | Callback checked `cur.Alive` without `cur.Generation != castGen` |
| `SwordGodActions._event('sword_space')` | `Cast(2)` queued callback | `match` | Checks target alive/gen/buff version, consumes `355301` & `355202`, deals 1x/3x physical + 15% missing-HP true damage, applies `355305` |
| `SwordGodActions.cast` | `Cast` | `diff` | Slot 2 `tgt.IsNPC` misses summons; slot 10 calls `SetMotion(..., dir=0, ...)` + `emitMoveScene` causing duplicate `MoveEvent` with `Direction=0` instead of single `MoveEvent` with `Direction=8` |
| *(Go helper)* | `ShiftDeadlines` | `diff` | Registered deadlines in `OnSpawn` AND shifted them again in `ShiftDeadlines`, double-shifting on `Arena.ShiftAll` |
| *(Go interface)* | `HandlesSlot0Cast` | `match` | Returns `true` so rejected slot-0 casts preserve stealth |
| *(Go interface)* | `SetBorrowedMode` | `match` | Sets `t.borrowed` |

---

## 2. Go-vs-Python Findings (by Severity)

### High
1. **Double-shifting deadlines on `Arena.ShiftAll` (`OnSpawn` + `ShiftDeadlines`)**:
   - `OnSpawn` registered `&t.eNextCharge, &t.walkPrev, &t.walkEnd, &t.walkNextAt` via `a.RegisterDeadline(...)`, AND `ShiftDeadlines` unconditionally shifted the same 4 fields again. On `Arena.ShiftAll(deltaMS)`, all 4 deadlines shifted by `2 * deltaMS`.
   - Fix: Track `registered bool` in `OnSpawn`; in `ShiftDeadlines`, skip shifting when `t.registered` is true (still shifting in borrowed mode where `OnSpawn` is never called).
2. **Kakashi borrowed-E corruption in `Update`, `syncECharge`, `emitCD`, `CooldownPacket`**:
   - Python `borrowed_e_rules.py` overrides `update` with `borrowed_update` (only calls `sync_speed`), and `borrowed_e.py` intercepts `_cooldown` so donor CD packets do not overwrite Kakashi's slot 1.
   - Go `SwordGodBehavior.Update` ran full walking MP gain (+5 MP), 2s idle MP wipe (-100 MP), and E charge regen on Kakashi; `syncECharge` overwrote Kakashi's `Cooldowns.Get(1).Charges` (disabling CDR on Kakashi's E); `emitCD` and `CooldownPacket` emitted `355201` S1572 packets.
   - Fix: Guard `Update` (`if t.borrowed { self.SyncSpeed(a, nowMS); return }`), `OnSpawn`, `Speed`, `syncECharge`, `emitCD`, and `CooldownPacket` on `t.borrowed`.
3. **Duplicate `S1572` cooldown packet on every `Cast` + 0-target Space stealth/CD omission risk**:
   - `Cast` called `t.emitCD(a, self, slot)` and `TankActor.executeCast` (`actor.go:3543`) also called `t.Behavior.CooldownPacket(a, t, req.Slot, nowMS)`, emitting `S1572` twice per cast. Simply skipping `emitCD` inside `executeCast` would break 0-target Space (`slot == 2`), where Python returns `[self._cooldown(2)]` (so `castEmitted` must be true to clear `PKSafeUntil` and break stealth `358902`/`510501`).
   - Fix: Emit `t.emitCD(a, self, slot)` in `Cast` at the exact Python point, record `t.emittedCastCDSlot = slot` when inside `executeCast` (`a.ActiveCaster == self && a.CurrentSlot == slot && a.DamageContextID != 0`), and have `CooldownPacket` consume `t.emittedCastCDSlot` and return `nil` once during that `executeCast` call while returning `&pkt` for all direct/external callers.
4. **R (`slot == 10`) knockback emits duplicate `MoveEvent` with wrong `Direction` (`0` instead of `8`)**:
   - `swordgod.go:405` called `tgt.SetMotion(a, origin, pDest, 720, 0, 1, nowMS)` (dir=0 causes `SetMotion` to append a `MoveEvent` at `Start` with `Direction: 0`), then called `emitMoveScene` (`kit_helpers.go:52`) which appended a second `MoveEvent` at `Dest` also with `Direction: 0`.
   - Python (`swordgod_actions.py:273-275`) emits a single `move_event(target.motion[1], 720, 1)` with `direction=8`.
   - Fix: Pass `dir = 8` to `tgt.SetMotion` and append a single `arena.MoveEvent` at `intPoint(tgt.Motion.Dest)` with `Speed: 720, Direction: 8, Kind: 1`.
5. **`target.IsNPC` check in E (`355202` mark) and Space (`355301` lock) misses non-player summons/objects (`NPCTemplateID != 0`)**:
   - Python checks `target.info.get('npc_template')` (`swordgod_actions.py:126, 238`), which excludes all summons (e.g., Kakashi wood `20003`), NPCs, robo, map objects, and bases.
   - Go only checked `target.IsNPC`, allowing `355202` and `355301` to hit `IsSummon` / `NPCTemplateID != 0` entities (such as Kakashi's wood where `IsNPC == false`).
   - Fix: Use `isSwordGodNonPlayer(target)` checking `IsNPC || NPCTemplateID != 0 || IsSummon || IsMapObject || IsRobo || IsBase`.

### Medium
6. **`resource` checked `InStasis(nowMS)` instead of `NoelBoxID != 0` & lacked `ResourceProvider`**:
   - Python `_resource` (`swordgod_actions.py:41`) checks only `getattr(self, 'noel_box', None)` (`self.NoelBoxID != 0`), not `DoraTravel` or buff `357402`.
   - Also `SwordGodBehavior` did not implement `arena.ResourceProvider` (`AddResource`), so external MP grants/drains (Athena shield, Doraemon, TimeGoddess, Medusa, Naruto) failed to update SwordGod's `[0, 100]` energy pool and `walkEnd`.
   - Fix: Check `self.NoelBoxID != 0` in `resource` and implement `AddResource`.
7. **50ms `sword_fire` callback lacked `cur.Generation != castGen` check**:
   - In borrowed mode (where `OnSpawn` is not run), checking `cur.Generation != castGen` prevents stale windups across respawn.

### Low
8. **`cleanseAll` missing `b.EffectType` fallback & `Update` deadline clarity**:
   - Added `if et == 0 { et = b.EffectType }` in `cleanseAll`, `(!t.walkNextAt.Active || nowMS >= t.walkNextAt.AtMS)` and `t.walkEnd.Due(nowMS)` in `Update`, and `cast == nil` guard in `HandleFlight`.

---

## 3. Fixes Applied

- Updated `server-go/internal/domain/tanks/swordgod.go`:
  - Added `registered bool` and `emittedCastCDSlot int` to `SwordGodBehavior` (initialized `emittedCastCDSlot: -1`).
  - Guarded `ShiftDeadlines` with `if deltaMS == 0 || t.registered { return }`.
  - Guarded `OnSpawn`, `Speed`, `syncECharge`, `emitCD`, `CooldownPacket`, and `Update` with `t.borrowed`.
  - Added `emittedCastCDSlot` coordination between `emitCD` and `CooldownPacket` so `Cast` emits `S1572` once at the Python position even on 0-target Space casts.
  - Changed `resource` stasis guard from `self.InStasis(nowMS)` to `self.NoelBoxID != 0` and implemented `AddResource` (`arena.ResourceProvider`).
  - Added `isSwordGodNonPlayer` helper for E mark (`355202`) and Space lock (`355301`).
  - Added `castGen` generation check to the 50ms `sword_fire` callback and `cast == nil` guard in `HandleFlight`.
  - Fixed R knockback to call `tgt.SetMotion(a, origin, pDest, 720, 8, 1, nowMS)` and emit one `arena.MoveEvent` with `Direction: 8, Kind: 1`.
  - Added `et == 0` fallback to `b.EffectType` in `cleanseAll`.
- Expanded `server-go/internal/domain/tanks/swordgod_parity_test.go` with full end-to-end lifecycle & `ShiftAll` regression tests.

---

## 4. Shared-File Issues (Deferred to Phase 3)

1. **`server-go/internal/domain/tanks/kit_helpers.go:52-60` (`emitMoveScene`)**:
   - `emitMoveScene` constructs `arena.MoveEvent` without setting `Direction: 8`, whereas Python `combat_protocol.move_event` packs `direction = 8`. (`swordgod.go` avoids `emitMoveScene` and constructs `arena.MoveEvent{..., Direction: 8}` directly.)
2. **`server-go/internal/domain/arena/actor.go:717-739` (`TankActor.Cleanse`)**:
   - External cleanses (`target.Cleanse(a, nowMS)` from Athena/Hikari/Doraemon/Angel) do not invoke a behavior-level cleanse hook, so SwordGod's override `SwordGodActions.cleanse` (which also strips enemy buffs with `nEffectType in (30, 35, 36, 39, 62, 66)` regardless of `iAspect`) only runs on self-R (`cleanseAll`), not on external cleanses.
3. **`server-go/internal/domain/tanks/borrowed_e_rules.go:148-170` (`CapMP100` for Kakashi borrowing SwordGod E)**:
   - `beginDonorRun` temporarily sets `self.MP = 100`, `SwordGodBehavior.resource(-100)` calls `AddMP(-100)` which queues `SceneUpdate.MP = 0`, and `endDonorRun` restores `self.MP = realMP - 100` (e.g., 40) without emitting the corrected `SceneUpdate.MP = 40` (whereas Python `borrowed_e.py:154-156` calls `self._host._resource(-100)` once and emits `40`). Also in borrowed mode, `self.Cooldowns.Get(1)` is Kakashi's non-charge slot, so `self.SkillCooldown(a, 2000, 1)` applies CDR to `donorCD1` unlike Python `crystal_combat.py:48-51` (`hasattr(actor, 'e_next_charge')`).

---

## 5. Known Python Bugs (ADR-0005)

- **Passive `sword_aura` uses `math.dist <= 360` with `enemies(self)` (`area=False`) and `on_spawn` does not reset `e_count`/`e_next_charge`**: Go preserves this faithfully.
- **Space `sword_space` does not check caster `self.alive` or `self.generation` before dealing damage**: Go preserves this faithfully.
- **R (`slot == 10`) still gated by `skill_sealed` in `TankActions.handle`**: `SwordGodActions.cast` bypasses `skill_sealed(10, now)` for `slot == 10`, but `TankActions.handle` (`tank_actions.py:1879`) still checks `not self.skill_sealed(slot, now)` for `C503`, so silence/petrify (`35`/`66`) blocks player `C503` R while stun/knockup/charm (`30`/`62`) is allowed. Go `HandleInput` (`actor.go:3490`) mirrors this.

---

## 6. Skill Description vs Python Discrepancies

1. **`[355101]` 月下独饮 vs `[355401]` 万古销愁 Passive**:
   - `[355101]` XML says: enemy within 360 -> +25% move speed; stop moving > **1.5s** -> lose energy; `szDesc2` describes R's cleanse/buff.
   - `[355401]` XML says: **no** enemy within 360 -> +25% move speed **and +25% physical attack**; stop moving > **2s** -> lose energy.
   - Python (`swordgod_actions.py:60-65, 106, 150`): implements enemy **present** within 360 -> +25% move speed only (explicitly omitting +25% AP per `# Q37`), and **2000ms (2s)** walk timeout. Go matches Python.
2. **`[355201]` 龙泉出匣 (E) Ignore Armor vs Ignore Damage Reduction**:
   - XML says: "最多可无视伤害减免造成#PH_200%_IC#的物理伤害" (ignore damage reduction).
   - Python (`swordgod_actions.py:122`): passes `ignore_armor=True` (ignores armor, not `ignore_reductions`). Go matches Python (`IgnoreArmor: true`).
3. **`[355301]` 九天神剑 (Space) Energy Scaling**:
   - XML says: physical damage + 15% target missing HP true damage, scaled by energy up to **+50%**.
   - Python (`swordgod_actions.py:197-198, 214`): physical base scales up to **+25%** (`1 + D('.25') * energy / 100`), and the 15% missing-HP true damage (`missing * D('.15')`) does **not** scale with energy. Go matches Python.
4. **Passive XML Buff IDs (`355104`, `355105`, `355106`, `355112`)**:
   - XML defines these passive buff templates, while Python implements the passive directly via `on_spawn`/`update`/`sword_aura`/`_speed` without applying those buff IDs. Go matches Python.
