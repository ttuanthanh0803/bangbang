# Parity Audit Report: `tank_athena` (`10000085`)

- **Python Oracle:** `server/domain/actions/athena_actions.py` (`AthenaActions`), plus `server/domain/battle/tank_actions.py`, `server/domain/battle/borrowed_e.py`, `server/domain/battle/borrowed_e_rules.py`, `server/domain/bots/bot_ai02.py`
- **Go Implementation:** `server-go/internal/domain/tanks/athena.go` (`AthenaBehavior`)
- **Dedicated E2E Parity Tests:** `server-go/internal/domain/tanks/athena_parity_test.go`
- **Recommended Status:** `verified` (all `athena.go` parity findings resolved and verified under `-race` against live Python-oracle outcomes and all 81 M6 golden vectors; `go build ./...` succeeds with exit code `0`. Two minor cross-package items in `kakashi.go` and `bots/` are documented below for their respective unit owners.)

## Findings

1. **[HIGH -> FIXED] Dead `Init` method left `rNextCharge` unregistered with `Arena.Deadlines` (`ShiftAll` clock drift) (`athena.go:153`)**:
   - `TankBehavior` does not declare an `Init` method and `Arena` never calls `.Init(...)`, so the prior `Init` method (`a.RegisterDeadline(&t.rNextCharge)`) was dead code and `AthenaBehavior` did not implement `ShiftDeadlines`. On `Arena.ShiftAll(deltaMS)` (pause/resume), `t.rNextCharge` did not shift while `a.pending` did, drifting R charge regeneration.
   - Fixed by removing dead `Init` and registering `a.RegisterDeadline(&t.rNextCharge)` inside `OnSpawn` (`athena.go:153`), while leaving `rNextCharge` out of `ShiftDeadlines` so it is never double-shifted.

2. **[HIGH -> FIXED] `OnSpawn` wrongly reset `rCount = 3` and `rNextCharge.Clear()` on respawn (`athena.go:149-162`)**:
   - Python (`athena_actions.py:17, 35-38`, `tank_actions.py:1434`) initializes `r_count, r_next_charge = 3, 0` once in `__init__` and does not reset R charges or active slot cooldowns across death/respawn in `on_spawn`.
   - Go previously forced `t.rCount = 3` and `t.rNextCharge.Clear()` in `OnSpawn`, wiping spent R charges and active recharge timers after death/respawn.
   - Fixed by removing `t.rCount = 3` and `t.rNextCharge.Clear()` from `OnSpawn`, setting `self.MaxMP` and `self.MP` with XML fallback `150` (`TankUpTemplate_table.xml`: `iMp=150`), and initializing slot metadata without altering active cooldown ends.

3. **[HIGH -> FIXED] Missing `HandlesSlot0Cast()` caused rejected slot-0 casts to fall back to generic physical basic shot (`athena.go:42`)**:
   - Python (`athena_actions.py:192-212`, `tank_actions.py:1895-1912`) handles all slot-`0` validation inside `AthenaActions.cast` and returns `[]` on rejection (`start == dest`, `!Inside(dest)`, `Blocked`, `SkillSealed`, or cooldown) without changing `pk_safe_until`, cooldowns, or breaking stealth (`358902` / `30105` / `510501`).
   - Go previously omitted `HandlesSlot0Cast() bool`, so when `Cast` returned `false` on rejected slot-`0` inputs (`C510` or `C503 slot=0`), `TankActor.executeCast` (`actor.go:3392-3412`) fell through to the default physical basic attack fallback.
   - Fixed by implementing `func (t *AthenaBehavior) HandlesSlot0Cast() bool { return true }`.

4. **[HIGH -> FIXED] Missing `CooldownPacket` override, `Cooldowns[10].Charges` sync (`SkillCooldown` CDR parity), per-charge `Update` `S1572`, and duplicate-`S1572` guard (`athena.go:52-126, 179-190, 278-280, 317-320, 367-369, 391, 420-422`)**:
   - Python (`athena_actions.py:26-33, 44-49, 249, 259, 293, 298`) encodes `S1572` with `(r_count, r_next_charge)` on slot `10`, skips Crystal/BattleLevel CDR on slot `10`'s `2000ms` cast interval (`crystal_combat.py:49`, `battle_levels.py:64-66`), applies CDR to `6000ms` R recharge (`slot=None`) and slots `1/2`, and appends one `S1572` per recovered charge inside `while self.r_next_charge <= now`.
   - Go previously omitted `CooldownPacket`, never populated `Cooldowns[10].Charges`, called `skillCooldown(a, baseCD)` with `slot = -1` (wrongly applying CDR to slot `10`'s `2000ms` cast gap and bypassing actor CDR when `ActiveCaster` was unset), and emitted `S1572` only once after `Update`'s charge loop.
   - Fixed by implementing `CooldownPacket`, adding `syncRSlot` and `syncCooldownSlots`, switching to `self.SkillCooldown(a, baseCD, slot)` in `Cast` and `self.SkillCooldown(a, 6000, -1)` for R charge recovery, emitting `t.emitCD(a, self, 10)` per iteration inside `Update`, and gating `t.emitCD` in `Cast` with `if !t.borrowed && a.ActiveCaster != self` so `executeCast` emits exactly one `S1572`.

5. **[HIGH -> FIXED] `athena_e` `+50ms` callback checked `t.BaseBehavior.Blocked(...)` (always `false`) instead of core `TankActions.blocked('attack', now)` (`athena.go:200-202, 340-346`)**:
   - Python (`athena_actions.py:119`) checks `if not self.alive or self.skill_sealed(1, now) or super().blocked('attack', now): return self.interrupt(now)`.
   - Go previously called `t.BaseBehavior.Blocked`, which is a stub returning `false`, so charm (`62`), stasis (`NoelBoxID`, `DoraTravel`, `357402`), Dracula ritual, CaoCao hostage, and disarm (`320311`) failed to interrupt `athena_e` at `T+50ms`.
   - Fixed by temporarily clearing `t.ready = nil` to evaluate `cur.Blocked(ar, "attack", dueMS) || cur.HasBuff(320311, dueMS)` (then restoring `t.ready = cast` and calling `t.Interrupt` if blocked), and adding `(action == "attack" && self.HasBuff(320311, nowMS))` to `AthenaBehavior.Blocked`.

6. **[HIGH -> FIXED] Missing `BorrowableBehavior` (`SetBorrowedMode`), `IsReady()`, and `Speed` vs `SpeedOverride` for Kakashi borrowed E and portals (`athena.go:44-50, 193-198, 218`)**:
   - Python (`borrowed_e_rules.py:134`) disables `AthenaActions._passive` for `10000085`, `BorrowedE._cooldown` suppresses Athena slot-1 `S1572`, and `KakashiBehavior.Speed` (`kakashi.go:362`) queries `s.donor.Speed` (not `SpeedOverride`). `map_portals.py:31` and `bots/execution.go:37` also query `IsReady()` via `TankActor.IsChannelingOrReady()`.
   - Go previously omitted `SetBorrowedMode(bool)` (causing Kakashi borrowed Athena E to execute `_passive` and emit Athena `S1572`), implemented `SpeedOverride` instead of `Speed` (leaving Kakashi able to move during the 50ms windup), and omitted `IsReady()`.
   - Fixed by implementing `SetBorrowedMode`, `IsReady()`, and `Speed`, and guarding `passive`, `CooldownPacket`, `emitCD`, `OnSpawn`, and `Update`'s `rNextCharge` when `t.borrowed` is true.

7. **[HIGH -> FIXED] `passive` (`359111`) and `R` (`359401`) target filters used `IsNPC` instead of `ID>>26 != 0 || IsNPC || IsSummon || IsMapObject` (`athena.go:213-225, 304-309`)**:
   - Python (`athena_actions.py:71, 246`) filters `a.id >> 26 == 0` so `_passive` excludes summons/NPCs and `R` prioritizes players (`id >> 26 == 0`) over summons/NPCs. In `arena.go:569, 585-586`, `SpawnSummon` sets `ObjectTypeRobo` (`ID >> 26 == 5`) with `IsSummon: true, IsNPC: false`.
   - Go previously checked only `IsNPC`, allowing `_passive` to heal allied summons and `R` to lock closer enemy summons ahead of enemy players.
   - Fixed by adding `isAthenaNonTank(a)` (`uint32(a.ID)>>26 != 0 || a.IsNPC || a.IsSummon || a.IsMapObject`) in both `passive` and `R` priority selection, and guarding `tgt.MaxHP != nil && tgt.MaxHP.Sign() > 0`.

8. **[HIGH -> FIXED] `athena_mark` (`359401`) AoE explosion wrongly excluded stealth/untargetable enemies and snapshotted positions (`athena.go:409-416`)**:
   - Python (`athena_actions.py:174-188`) iterates `list(self.arena.actors.values())` checking only `enemy.alive and enemy.camp != self.camp and math.dist(pos, enemy.position_at(now)) <= 96` live per iteration, hitting stealthed (`358902`) and untargetable enemies inside the 96px blast (while `damage()` still protects `in_stasis()`).
   - Go previously called `areaEnemyTargets(ar, cur, pos, 96, dueMS)`, which pre-filtered `!IsAreaTargetable` and snapshotted positions.
   - Fixed by iterating `ar.ActorsInOrder()` directly with live `enemy.Alive && enemy.Camp != cur.Camp && geometry.Dist(pos, enemy.PositionAt(dueMS)) <= 96` checks.

9. **[LOW -> FIXED] Defensive decimal cloning, MP fallback `150`, and `359113` guard (`athena.go:136, 155, 241, 315, 326`)**:
   - Updated fallback `iMp` from `100` to `150` matching `TankUpTemplate_table.xml`, cloned `power` and `self.MaxHP` into `athenaCast`, and guarded `self.HasBuff(359113, nowMS)` before scheduling `athena_hot`.

## Function map

| Python (`AthenaActions`) | Go (`AthenaBehavior`) | Status | Notes |
|---|---|---|---|
| `SLOTS`, `__init__` | `athenaSlots`, `AthenaBehavior`, `NewAthenaBehavior` | `match` | Initializes `rCount: 3`, `rNextCharge` cleared, `ready: nil`; `HandlesSlot0Cast`, `IsReady`, `SetBorrowedMode` wired |
| `_resource(delta)` | `AddResource`, `resource` | `match` | Clamped `[0, iMp]` (`150` XML default), suppressed during `InStasis`, emits `SceneUpdate.MP` when changed |
| `_cooldown(slot)` | `CooldownPacket`, `emitCD`, `syncRSlot` | `match` | Emits `S1572` (`<IBbQQI`, `26B`) with `(rCount, rNextCharge)` on slot `10` and `(-1, 0)` on `{0, 1, 2}` |
| `on_spawn(now)` | `OnSpawn`, `stepMP` | `match` | Registers `&t.rNextCharge`, sets `MP=MaxMP=iMp`, preserves R charges/cooldowns across respawn, applies `359101`, queues `+3000ms` MP ticks |
| `update(now)` | `Update` | `match` | Interrupts `ready` if `SkillSealed(1)`; recovers `rCount` up to `3` with `SkillCooldown(6000, -1)` emitting `S1572` per recovered charge |
| `_speed(now)` | `Speed` | `match` | Returns `0` while `ready != nil`, else `base` (works for both `TankActor.Speed` and `KakashiBehavior.Speed`) |
| `blocked(action, now)` | `Blocked` | `match` | Returns true when `ready != nil`, or `action == "attack" && HasBuff(320311)` |
| `interrupt(now)` | `Interrupt` | `match` | Clears `ready`, emits `S1583 (self.ID, 359201)`, calls `SyncSpeed` |
| `_passive(power, now)` | `passive` | `match` | Lowest HP% non-summon/non-NPC ally (`id >> 26 == 0`) within `300px` gets `359111` + `359112` + `1.5*power` heal; caster gets `359113` + 5x `0.3*power` HoT (`400..2000ms`); bypassed when `borrowed` |
| `_event('athena_mp')` | `stepMP` queued callback | `match` | Generation-checked `+10 MP` every `3000ms` while alive |
| `_event('athena_hot')` | `passive` queued `+400..2000ms` callbacks | `match` | Generation- and `BuffVersion(359113)`-checked `0.3*power` heal |
| `_event('athena_e')` | `Cast` slot `1` queued `+50ms` callback | `match` | Checks `ready == cast`, `Alive`/`SkillSealed`/`Blocked`; cleanses target, grants `359201` (`0.3*maxHP` shield + `AthenaShieldGrant` `Step=0.03*maxHP`), triggers `passive` |
| `_event('athena_blessing')` | `Cast` slot `2` queued `+3000ms` callback | `match` | Checks target alive/gen/`BuffVersion(359302)`, restores `0.3*maxHP` before `359302` expiry |
| `_event('athena_mark')` | `Cast` slot `10` queued `+1000ms` callback | `match` | Spawns `359701` (`+500ms` expire); live `96px` enemy loop deals `1.76*power` energy + `0.15*missing` true damage |
| `cast(slot, start, dest, target_id, now)` | `Cast` | `match` | Slot `0` (`359100` energy basic), slots `1/2` (`<=480px` ally), slot `10` (`rCount>0, MP>=50, <=600px`, `TeamVisible`, non-tank priority), slot-aware `SkillCooldown` |

## Cross-package callers/callees audit

- **`server-go/internal/domain/arena/actor.go`**:
  - `AthenaShield` refund (`actor.go:2533-2566`) tracks absorption exclusively on `"359201"` shields before `RemoveBuffByTemplate(359201)` clears `AthenaShield = nil` (`actor.go:466-468, 1587-1589, 1920, 2003`) and calls `ResourceProvider.AddResource(a, caster, 15*count, nowMS)`.
  - `359301` death floor (`actor.go:2500-2508`) clamps post-damage HP floor to `1` while `target.HasBuff(359301, nowMS)` is active, matching `tank_actions.py:1262`.
  - `executeCast` (`actor.go:3373-3413`) respects `HandlesSlot0Cast()` on rejected slot-`0` casts and emits `CooldownPacket` on accepted casts.
  - External core-layer observation: `TankActor.Blocked` (`actor.go:975-1001`) omits `320311` (handled directly inside `AthenaBehavior.Blocked` and `athena_e`) and evaluates `ForcedBasicActor` (`actor.go:982`) before `Behavior.Blocked`.
- **`server-go/internal/domain/arena/arena.go` & `packets.go`**:
  - `TeamVisible` (`arena.go:498-528`) handles `960px` radius, stealth/reveal (`26`/`32`), and wall LoS across camp scouts (note: unlike `bot_ai.py:observable`, `arena.go:TeamVisible` does not filter non-turret `IsMapObject` or locked turrets).
  - `Arena.ShiftAll` (`arena.go:935-949`) shifts `rNextCharge` via `a.Deadlines.ShiftAll(deltaMS)`, shifts all queued callbacks (`stepMP`, `athena_hot`, `athena_e`, `athena_blessing`, `athena_mark`, `RemoveObject`) in `a.pending`, and preserves permanent `359101` (`math.MaxInt64`).
  - `TeamSpaceCooldowns` (`packets.go:1178-1265`) uses `CooldownPacket(a, 2, nowMS)` for teammate `359301` portraits.
- **`server-go/internal/domain/tanks/kakashi.go` & `borrowed_e_rules.go`**:
  - `borrowed_e_rules.go:66` configures `10000085: {DisabledPassives: []string{"_passive"}}`; `kakashi.go:748-750` invokes `SetBorrowedMode(true)` and `kakashi.go:362` invokes `s.donor.Speed(...)`.
  - Cross-package note in `kakashi.go`: `KakashiBehavior` does not implement `arena.ResourceProvider` (`AddResource`), so when Kakashi casts borrowed Athena `E`, `actor.go:2559` cannot grant Chakra on shield absorption (`kakashi.go` ownership).
- **`server-go/internal/domain/tanks/daredevil.go` & `dracula.go`**:
  - Both check `HasBuff(359301, dueMS)` (`daredevil.go:479`, `dracula.go:556`) so execute skills ignore `359301` death floor as specified ("但可被斩杀").
- **`server-go/internal/domain/bots/`**:
  - `profiles.go:56, 100` (`ProfileAI02`, `LAST_STAND: {1, 2}`), `profiles_ai01_20.go:1170, 1399-1445, 1966-1970`, `teamwork.go:97`, `controller.go:1281`, `setup.go:71` are wired for `10000085` (minor note: `profiles_ai01_20.go:1966` omits checking `rCount > 0` before proposing slot `10`, safely gated by `AthenaBehavior.Cast`).
- **XML Templates (`data/xmlpack/`)**:
  - `TankBaseTemplate_table.xml` (`10000085`: `359100/359201/359301/359101/359401`); `TankUpTemplate_table.xml` (`iMp=150`, Level 5 `HP=3360, EgAtk=293, Speed=160, FireInterv=1000`); `SkillTemplate_table.xml` (`359100` `480px/700ms`, `359111` `300px`, `359201` `CD 8000 / Ready 50 / Range 480`, `359301` `CD 25000 / Range 480`, `359401` `CD 6000 / Stack 3 / StackCD 2000 / MP 50 / Range 600`); `BuffTemplate_table.xml` (`359101`: `-1`, `359112`: `1000ms`, `359113`: `2000ms`, `359201`: `2000ms`, `359301`: `3050ms` overridden to `3000ms` by cast, `359302`: `3000ms`, `359401`: `1000ms`); `SceneItem_Templet.xml` (`359701`).

## Known Python bugs ported faithfully

- **`359301` XML `iPersistTime` (`3050ms`) overridden to `3000ms` in `cast(2)`**: `athena_actions.py:287` passes `duration=3000` so `359301` expires at `T+3000ms` right after `athena_blessing` (`T+3000ms`), rather than `3050ms` in XML.
- **`R` charges and active slot cooldowns persist across death/respawn**: `athena_actions.py:35-38` resets `mp` in `on_spawn` without resetting `r_count`, `r_next_charge`, or `cooldowns`, and `update` recovers `r_count` even while dead.
- **Passive `359113` HoT 5th tick (`T+2000ms`) and `athena_blessing` (`T+3000ms`) fire on the same tick as buff expiry**: `unbuff` expires with `expired=True` (preserving `buff_versions`), allowing the queued heals on the same tick to succeed.
- **`athena_mark` (`359401`) detonates even if Athena died during the `1000ms` fuse, and hits stealthed enemies within `96px`**: `athena_actions.py:160-189` checks only target alive/generation/`buff_versions[359401]`, not caster alive/generation or `is_area_targetable`.

## Python-oracle verification

- Executed `BattleArena` + `AthenaActions` (`server/domain/actions/athena_actions.py`, `seed=1085`, Level 5 Athena `3360 HP / 150 MP / 293 EgAtk / 160 Speed / 1000ms Interval` vs Level 5 Gundam `2816 HP / 128 Armor / 141 EgArmor`):
  - Basic `359100`: Gundam HP `2816 -> 2602.131`.
  - E `359201` on wounded ally (`1500 HP`): speed `0`, `blocked('attack') == True` during `50ms` windup; at `+50ms` ally HP `1500 -> 1939.500` (`359111`), shield `359201 = 1008.000`; `250` true damage absorbed -> remaining `758.000`, `Athena MP 50 -> 80` (`absorbed=48.400`); `800` true damage breaks shield -> ally `1897.500`, `Athena MP -> 150`, `athena_shield = None`.
  - Passive `359113` 5x HoT ticks from `2000 HP`: `2087.900 -> 2175.800 -> 2263.700 -> 2351.600 -> 2439.500` (`has_buff(359113) == False` at 5th tick).
  - Space `359301`/`359302` on ally (`500 HP`): ally HP -> `939.500`, `359301` & `359302` end at `T+3000ms`; `5000` lethal true damage under `359301` -> HP `1.000`, `alive=True`; at `T+3000ms` blessing heals `+1008 -> 1009.000`, `has_buff(359301) == False`.
  - R `359401` on `2000 HP` Gundam: `MP 150 -> 100`, `r_count 3 -> 2`, `r_next_charge = T+6000`, `cd10 = T+2000`; at `T+1000ms` Gundam HP -> `1501.191`, object `359701` spawns and expires at `T+1500ms`.
  - Crystal CDR (`[16, 2, '-0.2']`): `cd1=6400`, `cd2=20000`, `cd10=2000` (charge slot interval unchanged), `r_next_charge=+4800`; after death & respawn at `+2200ms`, `mp=150`, `r_count=2`, `r_next_charge`, and active cooldowns preserved.
  - Kakashi (`10000055`) borrowed Athena E: Kakashi speed `0` during windup, ally shield `854.400` at `+50ms`, ally HP unchanged (`1500`), Kakashi HP unchanged (`2000`) and zero `359113` buff.

## Tests added / run

- Added `server-go/internal/domain/tanks/athena_parity_test.go`:
  - `TestAthenaSpawnMPRegenBasicAndSlot0StealthReject`
  - `TestAthenaEReadyCleanseShieldMPRefundAndPassive`
  - `TestAthenaEInterruptCharmSealTargetDeathAndBorrowedE` (subtests `stun_effect_30`, `seal_effect_35_in_update`, `charm_effect_62_at_50ms`, `noel_stasis_at_50ms`, `target_death_during_windup`, plus Kakashi borrowed Athena E)
  - `TestAthenaSpaceDeathFloorBlessingAndTeamSpaceCooldown`
  - `TestAthenaRAutoLockChargesCDRMarkDeathRespawnAndShiftAll`
- Commands run after final edits:
  - `cd /opt/project/BangBang_Offline/server-go && gofmt -w internal/domain/tanks/athena.go internal/domain/tanks/athena_parity_test.go` -> PASS
  - `cd /opt/project/BangBang_Offline/server-go && go build ./...` -> PASS (exit code `0`)
  - `cd /opt/project/BangBang_Offline/server-go && go test -v -race -count=1 -run "Test.*Athena|TestGoldenDiffAll81M6Tanks" ./internal/domain/tanks/...` -> PASS (`8.121s`, all 81 `TestGoldenDiffAll81M6Tanks/*` including `10000085_AthenaActions` and all 5 `TestAthena*` suites)
  - `cd /opt/project/BangBang_Offline/server-go && go test -v -race -count=1 -run "TestAll91PlayableTanksRegisteredAndDeadlineSafe|TestReflectionAllM2TankStates" ./internal/domain/tanks/...` -> PASS (`146.664s`) — run prior to final 1-line `IsReady()` addition; full `TestGoldenDiffAll81M6Tanks` + all `TestAthena*` tests re-ran and passed after final edit.
