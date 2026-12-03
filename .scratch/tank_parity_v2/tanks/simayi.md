# Parity Review: simayi (`10000098`, `SimayiActions`)

- **Python oracle:** `server/domain/actions/simayi_actions.py`
- **Go implementation:** `server-go/internal/domain/tanks/simayi.go`
- **Go parity tests:** `server-go/internal/domain/tanks/simayi_parity_test.go`
- **Tank ID:** `10000098` (`Tư Mã Ý`, `nBullet=373100`, `nSkill1(E)=373201`, `nSkill2(Space)=373301`, `nSkill3(Passive)=373101`, `nSkill4(R)=373401`)

---

## Function Parity Table

| Python Symbol | Go Symbol | Status | Notes |
|---|---|---|---|
| `SLOTS` | `simayiSlots` | `match` | `{0: 373100, 1: 373201, 2: 373301, 10: 373401}` |
| `SimayiActions.__init__` | `newSimayiBehavior` | `match` | `eCount=3`, `rCount=2`, `eNextCharge=0`, `rNextCharge=0`, `orbCount=0` |
| `SimayiActions._cooldown` | `SimayiBehavior.emitCD` / `CooldownPacket` | `diff` | `emitCD` guards on `if a.ActiveCaster == self` which suppresses `S1579` (`changed=true`) during Space cast and suppresses slot 2 `S1579`/`S1572` on R kill |
| `SimayiActions._orbs` | `SimayiBehavior.setOrbs` | `match` | Caps at 3, removes `373102..373104`, applies `373101+orbCount` if > 0, emits changed CD for slot 2 |
| `SimayiActions.on_spawn` | `SimayiBehavior.OnSpawn` | `match` | Resets `orbCount=0`, registers deadlines, applies `373101`/`373111`, emits changed slot 2 CD, queues `5000ms` passive |
| `SimayiActions.update` | `SimayiBehavior.Update` | `match` | Loops `while end && end <= nowMS` for E (`6000ms`, max 3) and R (`8000ms`, max 2) using `SkillCooldown(..., -1)` |
| `SimayiActions._hit` | `SimayiBehavior.hit` | `diff` | Kill-reward check uses `!target.IsNPC` instead of checking all non-tank entities (`IsNPC \|\| IsMapObject \|\| IsBase \|\| IsSummon \|\| NPCTemplateID != 0`) |
| `SimayiActions.on_bullet_hit` | `SimayiBehavior.HandleFlight` (373100) + `hit` | `match` | `piercingStep` with `pierce=false`, `SchoolEnergy`, `Basic: true`, `SourceGeneration` |
| `SimayiActions._new_orb` | `SimayiBehavior.newOrb` | `diff` | Missing `EncodeSpawnObject` (`S1556`) on spawn and `NPCTemplateID = 373201`; `sima_orb_expire` uses `IsUntargetable` instead of `!IsAreaTargetable` |
| `SimayiActions._reduce` | `SimayiBehavior.reduce` / `roundNineTenths` | `match` | Exact `round(rem * D('.9'))` half-to-even rounding on `eNextCharge`, `rNextCharge`, and slot 2 CD; emits `S1572` for slots `1, 2, 10` |
| `SimayiActions._flight` | `SimayiBehavior.HandleFlight` | `diff` | Packet order: `BlownBullets` is queued before `s.hit(...)`, causing `EncodeCombatText` to flush `BlownBullets` in an earlier `S1564` before `S1605`/`HP`/`BuffAdd` |
| `SimayiActions._event('sima_remaining')` | `Cast` slot 2 closure (`+500ms`) | `match` | Checks `Alive && Generation == gen`, applies `373106` |
| `SimayiActions._event('sima_passive')` | `SimayiBehavior.queuePassive` | `match` | Re-queues `+5000ms` while alive & same generation; increments orb if `< 3` |
| `SimayiActions._event('sima_create')` | `Cast` slot 1 closure (`+300ms`) | `diff` | Uses `tgt.IsUntargetable` instead of `!tgt.IsAreaTargetable` (`enemies(self, area=True)`) |
| `SimayiActions._event('sima_volley')` | `SimayiBehavior.fireVolley` | `match` | Checks caster/target alive & generation; shoots homing `ThroughWalls: true` energy projectile with `simayiVolley` context |
| `SimayiActions.cast` (slot 0) | `SimayiBehavior.Cast` (slot 0) | `match` | Energy basic `373100` (`Basic: true`, `Raw: iEgAtk`) |
| `SimayiActions.cast` (slot 1) | `SimayiBehavior.Cast` (slot 1) | `diff` | Cast setup/charges/objects match; `+300ms` AoE filter uses `IsUntargetable` instead of `!IsAreaTargetable` |
| `SimayiActions.cast` (slot 2) | `SimayiBehavior.Cast` (slot 2) | `diff` | Target/visibility/volleys/buffs match; `setOrbs` `S1579` suppressed by `emitCD` guard |
| `SimayiActions.cast` (slot 10) | `SimayiBehavior.Cast` (slot 10) | `diff` | Cone filter uses `IsUntargetable` instead of `!IsAreaTargetable`; `SetMotion` passes `dir=0` instead of `dir=8` causing duplicate `MoveEvent` for both enemies and orbs |
| `SimaOrb.snapshot` | *(missing in Go)* | `missing-in-go` | `EncodeSpawnObject` (`S1556`, template `373201`) never emitted on orb spawn |
| `SimaOrb.sync_speed` | *(handled in `actor.go`)* | `match` | Orb speed never changes (`373202..373440`, `373403` have no speed modifiers) |
| `SimaOrb.despawn` / `_respawn` | `simaOrbBehavior.despawn` | `diff` | Queues `ar.RemoveActor(id)` at `+3000ms`, emitting a duplicate `S1564 Removed` packet and deleting tombstones early before `+8000ms` expiry |
| `SimaOrb._event('sima_orb_expire')` | `newOrb` (`+8000ms` closure) | `diff` | Uses `IsUntargetable` instead of `!IsAreaTargetable` |
| `SimaOrb._event('sima_orb_push')` | `SimayiBehavior.queueOrbPush` | `match` | `enemies(owner)` (`IsUntargetable`), `2.04 * power`, `reduce`, `373421`, `newOrb`, `373403` cleanup |

---

## Go-vs-Python Findings

### High
1. **Missing `S1556` (`EncodeSpawnObject`) and `NPCTemplateID = 373201` on `SimaOrb` spawn (`simayi.go:217-233`, `614-619`):**
   Python `SimayiActions._new_orb` emits `orb.snapshot(now)` (`1556` with template `373201`) **before** applying `373202`, `373203`, `373204`, `373440` (`1558`). Go's `a.SpawnSummon` calls `simaOrbBehavior.OnSpawn`, neither of which emits `EncodeSpawnObject`, and `NPCTemplateID` remains `0`.
2. **Duplicate `MoveEvent` on R (`slot 10`) enemy knockback and orb push (`simayi.go:454-458`, `466-478`):**
   `tgt.SetMotion(a, pos, pdest, 504, 0, 1, nowMS)` and `orb.SetMotion(a, pos, endpoint, 960, 0, 1, nowMS)` pass `dir=0` instead of `dir=8`. Because `TankActor.SetMotion` emits a `MoveEvent` whenever `dir != 8`, and `simayi.go` immediately calls `emitMoveScene(...)`, two `MoveEvent`s are emitted per pushed enemy/orb (Python emits one, verified in `tanks_m6_vectors.json` frame `1001400`).
3. **`emitCD` suppresses `S1579` and cross-slot `S1572` during `Cast` (`simayi.go:87-90`):**
   `if a.ActiveCaster == self { return }` skips:
   - `S1579` (`changed=true`) when Space (`slot 2`) calls `setOrbs(0)` (Python `tanks_m6_vectors.json` frame `1000800` emits `1579` before orb despawn and `1572` at the end of cast).
   - `S1579` + `S1572` for `slot 2` when R (`slot 10`) kills an enemy tank inside `s.hit(...)`.
   Guarding only on `a.ActiveCaster == self && a.DamageContextID != 0 && !changed && slot == a.CurrentSlot` matches Python while still letting `executeCast` emit the single `S1572` for `req.Slot`.
4. **AoE target filtering uses `IsUntargetable` instead of `!IsAreaTargetable` (`simayi.go:243`, `420`, `443`):**
   Python uses `enemies(self, area=True)` (`target.is_area_targetable()`) in `sima_create` (E), `sima_orb_expire`, and `cast` slot 10 (R cone). Go checked `tgt.IsUntargetable(...)`, skipping actors that are untargetable but area-targetable (e.g., `AreaWhileUntargetableProvider`).

### Medium
5. **Duplicate `S1564 Removed` packet from `ar.RemoveActor(id)` in `simaOrbBehavior.despawn` (`simayi.go:644-647`):**
   `despawn` already appends `self.ID` to `QueueSceneUpdate().Removed`. Scheduling `ar.RemoveActor(id)` at `nowMS+3000` calls `Arena.RemoveActor`, which appends `id` to `a.scene.Removed` a second time and deletes the orb actor even if its `+8000ms` expiry event is still pending.
6. **`HandleFlight` Space volley emits `BlownBullets` before `CombatText`/`HP`/`BuffAdd` (`simayi.go:327-353`):**
   Appending `BlownBullets` before `s.hit(...)` causes `EncodeCombatText` to flush `BlownBullets` in an earlier `S1564` packet. Python appends `blown_bullets` after `_hit`, `_buff`, and `restore_hp`.

### Low
7. **Kill-reward non-tank exclusion checks only `!target.IsNPC` (`simayi.go:199`):**
   Python checks `not target.info.get('npc_template')`, which excludes all summons, map objects, turrets, and bases. Checking `!(target.IsNPC || target.IsMapObject || target.IsBase || target.IsSummon || target.NPCTemplateID != 0)` prevents non-tank entities from triggering the 3-orb refill and Space CD reset.

---

## Fixes Applied

1. **Emit `EncodeSpawnObject` (`S1556`) and set `NPCTemplateID = 373201` on `SimaOrb` spawn (`simayi.go:229-243`, `604-623`):**
   - `simaOrbBehavior.OnSpawn` now sets `self.NPCTemplateID = 373201`, registers `&o.end`, `&o.pushPrev`, `&o.pushFinish`, and emits `arena.EncodeSpawnObject(..., 373201, ...)` before `newOrb` applies the 4 orb buffs (`373202, 373203, 373204, 373440`).
2. **Eliminate duplicate `MoveEvent` on R (`slot 10`) knockback & orb push (`simayi.go:444-466`):**
   - Changed `dir` from `0` to `8` in `tgt.SetMotion(..., 504, 8, 1, nowMS)` and `orb.SetMotion(..., 960, 8, 1, nowMS)` so `TankActor.SetMotion` suppresses its redundant `MoveEvent` and only `emitMoveScene` emits the authoritative move event.
3. **Allow `S1579` (`changed=true`) and cross-slot `S1572` inside `emitCD` during `Cast` (`simayi.go:87-90`):**
   - Changed the guard to `if a.ActiveCaster == self && a.DamageContextID != 0 && !changed && slot == a.CurrentSlot { return }`, matching Python's `S1579` emission in `cast` slot 2 and slot 2 `S1579`/`S1572` emission on R kill.
4. **Use `areaEnemyTargets` / `coneEnemyTargets` (`IsAreaTargetable`) for AoE hits (`simayi.go:239-243`, `418-420`, `439-441`):**
   - Replaced manual `IsUntargetable` loops in E (`sima_create`), R cone (`slot 10`), and orb expiry (`sima_orb_expire`) with `areaEnemyTargets` / `coneEnemyTargets` (`IsAreaTargetable` + pre-loop snapshot), matching Python `enemies(..., area=True)`.
5. **Remove duplicate `S1564 Removed` emission from `simaOrbBehavior.despawn` (`simayi.go:629-643`):**
   - Removed the delayed `ar.RemoveActor(id)` queue in `despawn` so each orb emits `Removed` exactly once on despawn.
6. **Fix `HandleFlight` Space volley `BlownBullets` packet ordering (`simayi.go:324-351`):**
   - Moved `a.QueueSceneUpdate().BlownBullets = append(...)` after `s.hit`, `373311..373314` `ApplyBuff`, and `RestoreHP` so `BlownBullets` is emitted after `CombatText`/`HP`/`BuffAdd`.
7. **Broaden non-tank kill-reward exclusion (`simayi.go:199-200`):**
   - Excluded `IsNPC || IsMapObject || IsBase || IsSummon || NPCTemplateID != 0` to match Python's `not target.info.get('npc_template')`.
8. **Added parity regression tests (`simayi_parity_test.go`):**
   - Added `TestSimayiParityOrbSpawnExpireAndSpaceVolley` and `TestSimayiParityRKnockbackOrbPushKillRewardAndShiftAll` covering `C503` E/Space/R lifecycle, `S1556`/`S1558`/`S1579`/`S1572`/`Moves`/`BlownBullets`/`Removed` packet invariants, orb expiry, pushed orb stun + 10% CDR + new orb, tank kill reward during R cast, `ShiftAll`, and death/respawn generation guards.

---

## Shared-File Issues (Deferred to Phase 3)

1. **`server-go/internal/domain/tanks/borrowed_e_rules.go:93` & `kakashi.go`**: `borrowedDonorRules[10000098]` declares `CustomOverrides: []string{"_hit:sima_hit"}` (suppressing Simayi's kill-reward orb refill / Space CD reset when Kakashi borrows E), but `kakashi.go` does not wire `sima_hit` when invoking `SimayiBehavior` as a donor.
2. **`server-go/internal/domain/arena/arena.go`**: Lacks a silent tombstone eviction helper (matching Python `HuluTurret._respawn` -> `self.arena.actors.pop(self.id, None)`) to reclaim despawned summons without emitting a duplicate `S1564 Removed` packet.
3. **`server-go/internal/domain/bots/profiles_ai01_20.go:2341-2351`**: Simayi AI07 lacks `push_aim` (aiming R to knock ground orbs into enemies) and the `orb_count + len(orbs) >= (1 if hp < 0.3 else 2)` Space gate from `server/domain/bots/bot_ai07.py:159-169`.
4. **`server-go/internal/domain/arena/actor.go:2135-2140` (`Respawn`)**: Does not emit `CooldownPacket` for all slots on human respawn before `OnSpawn`, unlike `TankActions._respawn`.

---

## Known Python Bugs (ADR-0005)

1. **`simayi_actions.py:461-476` (`sima_orb_push`)**: Triggers `owner._reduce` (10% CD reduction) and `owner._new_orb` when a pushed orb hits *any* enemy (`enemies(owner)`, including NPCs/turrets/minions), whereas the XML tooltip for `373401` specifies this triggers only on hitting enemy tanks ("命中敌方坦克时").
2. **`simayi_actions.py:53, 216` (`sima_passive`)**: Generates an orb every `5000ms` (matching `373401` `szDesc2`), whereas `373401` `szDesc` and `BuffTemplate` `373101.iCoolTime` state `3000ms`.
3. **`simayi_actions.py:448` (`sima_orb_expire`)**: Explodes with radius `96`, whereas `SkillTemplate` `373430.iSelectRange` is `144`.
4. **`simayi_actions.py:70, 86`**: `_hit` and `on_bullet_hit` call `self.damage(...)` without passing `source_generation=generation`, so only the kill-reward check validates generation (and `373100` deals `iEgAtk` energy damage even though XML `373100` lists `伤害类型：无`).

---

## Skill Description vs Python Discrepancies

| Skill / Buff ID | XML Description / Parameter | Python Oracle Behavior |
|---|---|---|
| `373100` (Basic) | `szDesc`: `伤害类型：无` | Deals `100% iEgAtk` Energy damage (`school='energy', basic=True`) |
| `373401` / `373101` (Passive) | `373401.szDesc`: every **3s** gains an orb; `Buff 373101.iCoolTime = 3000` | Generates an orb every **5000ms** (matches `373401.szDesc2`) |
| `373430` (Orb expire) | `SkillTemplate 373430.iSelectRange = 144` | Uses radius **96** around the orb (`math.dist <= 96`) |
| `373301..373340` (Space) | `szDesc`: "第一颗造成100%的能量伤害，每颗法球轰击造成的能量伤害将比上一颗提高50%" | Additive `+50%` of `iEgAtk` per hit (`1 + 0.5 * count`, capped at 10 stacks / `1000ms` window), matching `Buff 373311..373314` (`iStackAdd=0.5`); heals `50% iEgAtk` per hit |
| `373401` (R orb push) | `szDesc`: "命中敌方坦克时会在敌方位置生成一枚新的混沌法球并减少所有技能冷却10%" | Triggers orb spawn & 10% reduction on *any* enemy (including NPCs), and reduces only `e_next_charge`, `r_next_charge`, and `cooldowns[2]` (not `cooldowns[1]`, `cooldowns[10]`, or `cooldowns[0]`) |
