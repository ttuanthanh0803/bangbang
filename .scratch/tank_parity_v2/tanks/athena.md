# Tank Parity Review: `athena` (`10000085` / `AthenaActions`)

- **Python oracle**: `server/domain/actions/athena_actions.py` (`AthenaActions`)
- **Go implementation**: `server-go/internal/domain/tanks/athena.go` (`AthenaBehavior`)
- **Go tests**: `server-go/internal/domain/tanks/athena_parity_test.go`
- **Cross-references audited**:
  - `server/domain/battle/tank_actions.py` (`damage` lines 1263/1284-1300/1323-1324: `359301` death floor, `athena_shield` MP refund, `358902` stealth reveal on `hp_loss > 0`; `remove_buff` lines 773-774; `commit_hp` lines 904; `handle` lines 1842-1918)
  - `server/domain/battle/borrowed_e.py` (line 40: `athena_shield` in `SHARED`), `server/domain/battle/borrowed_e_rules.py` (`10000085`: `_passive` disabled)
  - `server/domain/battle/crystal_combat.py` (`cooldown` lines 39-60: `r_next_charge` unreduced slot 10 vs CDR-reduced `skill_cooldown(6000)`)
  - `server/domain/battle/quanvu_hint.py` (line 15: `359301` execute-immunity check)
  - `server/domain/actions/noel_actions.py` (`NoelBox.hold` lines 412-417: freezes `r_next_charge`)
  - `server/domain/bots/bot_ai02.py`, `bot_ai19.py`, `bot_teamwork.py`, `bot_ai.py` (`observable`)
  - `server-go/internal/domain/arena/actor.go`, `server-go/internal/domain/arena/arena.go`, `server-go/internal/domain/tanks/noel.go`, `server-go/internal/domain/tanks/kakashi.go`, `server-go/internal/domain/tanks/borrowed_e_rules.go`
  - `data/xmlpack/TankBaseTemplate_table.xml`, `TankUpTemplate_table.xml`, `SkillTemplate_table.xml` (`359100`, `359101`, `359111`, `359201`, `359301`, `359401`), `BuffTemplate_table.xml` (`359101`, `359112`, `359113`, `359201`, `359301`, `359302`, `359401`), `EffectTemplate_table.xml` (`359100`, `359111`–`359113`, `359201`–`359202`, `359301`–`359303`, `359401`, `359601`, `359701`–`359703`)

---

## Function Parity Table

| Python (`AthenaActions`) | Go (`AthenaBehavior`) | Status | Notes |
|---|---|---|---|
| `SLOTS` | `athenaSlots` | `match` | `{0: 359100, 1: 359201, 2: 359301, 10: 359401}` |
| `__init__` | `NewAthenaBehavior` | `match` | `rCount = 3`, `ready = nil`; `MP`/`MaxMP` initialized in `OnSpawn` (`iMp=150`) |
| `_resource(delta)` | `resource`, `AddResource` | `diff` | Go checked `self.InStasis(nowMS)` instead of `self.NoelBoxID != 0` (`getattr(self, 'noel_box', None)`), wrongly suppressing MP gain/spend during Dr. Strange `357402` exile stasis |
| `_cooldown(slot)` | `CooldownPacket`, `emitCD` | `match` | Overrides `CooldownPacket` for `{0,1,2,10}`; slot 10 emits `rCount` and `NextCharge`; `CooldownEnd(slot)` not zeroed when expired, matching Python `self.cooldowns[slot]` |
| `on_spawn(now)` | `OnSpawn`, `stepMP` | `match` | Sets `MP = MaxMP`, applies permanent `359101`, emits MP scene update, schedules 3000ms `stepMP` loop gated on `Alive && Generation`; preserves `rCount`/`NextCharge` across respawn; `syncCooldownSlots` changed to deterministic slice order |
| `update(now)` | `Update` | `diff` | Go stored `rNextCharge` on `AthenaBehavior` separately from `CooldownSlot(10).NextCharge`, so NoelBox `FreezeCooldowns` (`noel.go:637` -> `actor.go:742`) shifted `cs.NextCharge` while `Update` ticked/overwrote `t.rNextCharge`; fixed by storing `NextCharge` directly in `CooldownSlot(10).NextCharge` |
| `_speed(now)` | `Speed` | `match` | Returns `0` while `ready != nil`, else `base` |
| `blocked(action, now)` | `Blocked` | `match` | Blocks all actions while `ready != nil`, delegates to base + `320311` |
| `interrupt(now)` | `Interrupt` | `match` | No-op if `ready == nil`; clears `ready`, emits `S1583(self.ID, 359201)`, calls `SyncSpeed` |
| `_passive(power, now)` | `passive` | `match` | Skipped when `borrowed`; finds lowest `HP/MaxHP` alive same-camp tank (`!isAthenaNonTank`) within `300px` (tiebreak `ID`), emits `359111` skill scene + `359112` + `1.5*power` heal; applies `359113` and queues 5 `0.3*power` HoT ticks every `400ms` (same-tick 5th tick @ +2000ms preserves `BuffVersion`) |
| `_event('athena_mp')` | `stepMP` | `match` | Checks `Alive && Generation == gen`, re-queues `+3000ms`, adds `+10` MP |
| `_event('athena_hot')` | `passive` callback | `match` | Checks `Alive && Generation == gen && BuffVersion(359113) == ver`, heals `0.3*power` |
| `_event('athena_e')` | `Cast` slot 1 callback | `match` | Checks `t.ready == cast`; interrupts if dead/sealed/base-blocked; clears `ready`, `SyncSpeed`, checks target alive/generation, emits `359201` skill scene, `Cleanse`, `AddBuffShield(359201, 0.3*maxHP)`, sets `AthenaShield` (`step=0.03*maxHP`) if buff applied, calls `passive` |
| `_event('athena_blessing')` | `Cast` slot 2 callback | `match` | Checks target alive/generation/`BuffVersion(359302) == ver`; restores `0.3*maxHP` (same-tick @ +3000ms before `359301`/`359302` expiry) |
| `_event('athena_mark')` | `Cast` slot 10 callback | `match` | Checks target alive/generation/`BuffVersion(359401) == ver`; spawns object `359701` (`+500ms` expire); for all alive enemies within `96px` (including stealthed): `missing = MaxHP - HP` before hits, deals `1.76*power` energy then `0.15*missing` true damage |
| `cast(slot, start, dest, target_id, now)` | `Cast` | `match` | Slot 0 (`HandlesSlot0Cast`): energy basic `359100`, rejects `start == dest || !Inside(dest)`; Slots 1/2: alive ally within `480px`; Slot 10: `rCount > 0 && MP >= 50`, `!IsUntargetable`, `<= 600px`, `TeamVisible`, priority `(nonTank, dist, ID)`, unreduced 2000ms CD, CDR-reduced 6000ms charge regen |

---

## Go-vs-Python Findings

### Medium
1. **Duplicate `rNextCharge` field bypassed `NoelBox` `FreezeCooldowns` (`server-go/internal/domain/tanks/athena.go:32, 180-189, 390-392`)**
   - Python (`noel_actions.py:417`) freezes `r_next_charge` inside Noel's Gift Box (`329303`).
   - Go (`noel.go:637` -> `actor.go:742`) shifts `CooldownSlot.NextCharge` via `FreezeCooldowns(deltaMS)`. Because `AthenaBehavior` kept a separate `t.rNextCharge` field and synced it one-way to `cs.NextCharge`, `FreezeCooldowns` did not pause Athena's R charge timer: `Update()` continued ticking `t.rNextCharge`, recharged R while inside the box, and overwrote `cs.NextCharge`.
2. **`resource()` checked `self.InStasis(nowMS)` instead of `self.NoelBoxID != 0` (`server-go/internal/domain/tanks/athena.go:133`)**
   - Python `athena_actions.py:21` only suppresses `_resource` when `getattr(self, 'noel_box', None)` is truthy (`self.NoelBoxID != 0`), NOT for Dr. Strange's `357402` exile stasis (`in_stasis()`).

### Low
3. **Map iteration order in `syncCooldownSlots` (`server-go/internal/domain/tanks/athena.go:80`)**
   - `for slot, skillID := range athenaSlots` iterated a Go `map`. Changed to an ordered slice `[]int{0, 1, 2, 10}` for unconditional determinism.

---

## Fixes Applied
- `server-go/internal/domain/tanks/athena.go`:
  1. Removed duplicate `t.rNextCharge` field and stored Athena's slot-10 next-charge timestamp directly in `CooldownSlot(10).NextCharge` (so both `Arena.ShiftAll` via `TankActor.ShiftDeadlines` and `NoelBox` via `TankActor.FreezeCooldowns` shift it identically, while `ValidateNoUnregisteredTimeFields` remains clean).
  2. Updated `resource()` to check `if self.NoelBoxID != 0` instead of `self.InStasis(nowMS)` to match `athena_actions.py:21`.
  3. Replaced map iteration in `syncCooldownSlots` with ordered slice `[]int{0, 1, 2, 10}`.
- `server-go/internal/domain/tanks/athena_parity_test.go`:
  - Added `TestAthenaNoelBoxFreezeStrangeStasisMPAndPostDeathMarkBlessing` covering:
    - NoelBox (`329303`) freezing Athena's slot-10 `NextCharge` and suppressing MP regen while held, then resuming on box break;
    - Dr. Strange `357402` stasis NOT suppressing Athena's MP regen / shield MP refund (matching `athena_actions.py:21`);
    - Athena dying after casting Space (`359301`/`359302`) and R (`359401`): both Space's `+3000ms` blessing heal and R's `+1000ms` mark explosion still resolve even when Athena is dead (`!Alive`), while `stepMP` stops on death.

---

## Shared-File Issues (Deferred to Phase 3)
1. **`server-go/internal/domain/arena/actor.go:2732-2741` & `server-go/internal/domain/arena/actor_parity_test.go:285-289` (ROOT CAUSE of `TestAthenaRAutoLockChargesCDRMarkDeathRespawnAndShiftAll` failure at `athena_parity_test.go:718`)**:
   - Python `tank_actions.py:1323-1324` removes stealth buff `358902` whenever `hit.hp_loss > 0` in `damage()` (`if hit.hp_loss > 0 and target.has_buff(358902, now): packets.extend(target.remove_buff(358902, now))`).
   - Go `actor.go:2732-2741` does NOT remove `358902` on `HPLoss > 0` after `target.CommitHP(...)`, and `actor_parity_test.go:285-289` explicitly asserts the inverse (`expected buff 358902 to remain active upon taking damage`).
   - Consequently, `athena_parity_test.go:718` fails with `HP=2439.591/2816 stealth=true` (the 96px R mark explosion dealt the exact Python damage, but `actor.go` failed to clear `358902`).
2. **`server-go/internal/domain/arena/arena.go:508-538` (`TeamVisible` vs `bot_ai.py:observable`)**:
   - `TeamVisible` omits map 40's 600px vision cap, map 1/40 `maya_map.visible_from` fog check, and `_visible_kind` filtering for non-turret/non-barrier `map_object` and locked turrets.
3. **`server-go/internal/domain/arena/actor.go:2008` (`CommitHP` S1605 creditID)**:
   - On healing (`!t.HasDamageCredit`), Python `tank_actions.py:873` sets S1605 credit to `self.id`, whereas Go `actor.go:2008` sets it to `src.ID` when `src != nil`.
4. **`server-go/internal/domain/tanks/kakashi.go` (Borrowed Athena E shield MP refund)**:
   - When Kakashi borrows Athena's E and shields an ally, `athena.go` sets `AthenaShield.OwnerID = cur.ID` (Kakashi), and Python `tank_actions.py:1300` calls `caster._resource(15 * count)` to grant Kakashi Chakra. In Go, `KakashiBehavior` does not implement `arena.ResourceProvider`, so `actor.go:2696` skips the Chakra refund.
5. **`server-go/internal/domain/bots/profiles_ai01_20.go:1966-1970` (Bot AI02 R check)**:
   - Python `bot_ai02.py:235` checks `actor.r_count` before proposing slot 10 (`and actor.r_count`), whereas Go `profiles_ai01_20.go:1967` omits `rCount` check (harmless at cast time since `Cast` checks `rCount > 0`, but can affect choice ordering/fallback).

---

## Known Python Bugs (ADR-0005)
1. `AthenaActions._resource` checks `getattr(self, 'noel_box', None)` rather than `self.in_stasis()`, so Dr. Strange's `357402` exile stasis does not suppress Athena's MP gain/spend.
2. `AthenaActions.cast` slots `1` and `2` only check `target.alive and target.camp == self.camp and dist <= 480` without excluding non-tank allies (`id >> 26 != 0`), whereas `_passive` excludes non-tanks (`a.id >> 26 == 0`).
3. `AthenaActions._event('athena_mark')` checks `target.buff_versions.get(359401) == cast['version']` and `target.alive`, but does not check `self.alive` or `self.generation == cast['generation']`; similarly `athena_blessing` does not check `self.alive`.
4. `AthenaActions._event('athena_mark')` uses `enemy.max_hp - enemy.hp` before the energy hit (`1.76 * power`) and deals `0.15 * missing` true damage to all alive enemies within `96px` (including stealthed enemies, without `is_area_targetable()`).

---

## Skill Description vs Python Discrepancies
1. **E (`359201` 圣盾庇佑) target type & shield cap**:
   - `BuffTemplate 359201` has `iUseNum=10` and `fFixParam=0.03` without specifying the `30% MaxHP` shield cap in `EffectTemplate` (only in `szDesc`). Python computes `0.3 * max_hp` shield and `0.03 * max_hp` step (naturally capping at 10 steps at full shield) and allows targeting any same-camp actor (including summons/NPCs), whereas `szDesc` says "友方目标或自身".
2. **Space (`359301` 英雄不朽) buff duration & execute immunity**:
   - `BuffTemplate 359301` has `iPersistTime=3050` and `szBuffDesc` says `在3秒内生命不会降低至1点以下，但可被斩杀` ("but can be executed"). Python explicitly overrides duration to `3000ms` (`athena_actions.py:287`, matching `SkillTemplate` `szDesc` "持续3秒") and blocks executes (`tank_actions.py:1263` `hp_floor = D(1)`, `quanvu_hint.py:15`).
3. **Passive (`359101` / `359111` 战争艺术) self-HoT omission in passive entry**:
   - `SkillTemplate 359101` and `359111` `szDesc` mention only the `300px` lowest-HP ally `150%` heal, omitting the `2s` `150%` self-HoT (which IS documented under `SkillTemplate 359401` and implemented via `BuffTemplate 359113` / `_passive`). Also `BuffTemplate 359101` has `nRemoveEffect=359701`, which Python ignores.
4. **R (`359401` 战争艺术) missing-HP damage formula & upper cap**:
   - `EffectTemplate 359703` has `iEffectUpperType=2, fEffectUpperRate=0.1`, and `SkillTemplate 359401` `szDesc` says `对目标及其周围敌人造成176%的能量伤害并附加目标已失去生命15%的真实伤害`. Python (`athena_actions.py:180-188`) computes `0.15 * (enemy.max_hp - enemy.hp)` per enemy in the `96px` AoE with no upper cap.
