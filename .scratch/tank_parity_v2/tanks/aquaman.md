# Tank Logic Parity Review: `aquaman` (`10000110`)

- **Python Oracle:** `server/domain/actions/aquaman_actions.py` (plus `server/domain/battle/battle_runtime.py`, `tank_actions.py`, `melee_common.py`)
- **Go Target:** `server-go/internal/domain/tanks/aquaman.go`
- **Go Tests:** `server-go/internal/domain/tanks/aquaman_parity_test.go`
- **XML Reference:** `TankBaseTemplate_table.xml` (`10000110`), `SkillTemplate_table.xml` (`385100`, `385101`, `385111`, `385201`, `385211`, `385301`, `385321`, `385401`, `385411`, `385421`), `BuffTemplate_table.xml` (`385101`..`385423`)

---

## 1. Function Parity Table

| Python Symbol | Go Symbol | Status | Notes |
|---|---|---|---|
| `SLOTS`, `CHARGE` | `aquamanSlots`, `aquamanCharge` | `match` | `{0: 385100, 1: 385201, 2: 385301, 10: 385401}`, `(385311..385314, 385316)` |
| `AquamanActions.__init__` | `newAquamanBehavior`, `OnSpawn` | `match` | `mp=100`, `shots=0`, `ready=dash=r_window=nil` |
| `_skill(slot)` | `skillForSlot(slot)` | `match` | `0`->`385111` when `shots==2`; `2`->`385321` when `ready`; `10`->`385401+10*phase` when `rWindow` |
| `_cooldown(slot, changed)` | `CooldownPacket`, `emitCD` | `match` | Emits S1579 for `changed && id==1`, else S1572 with owner; suppressed in `borrowed` mode |
| `_resource(delta)` | `AddResource`, `self.AddMP` | `match` | Clamped `[0, 100]`, suppressed in `NoelBoxID != 0`, emits scene MP on change |
| `on_spawn(now)` | `OnSpawn` | `match` | Sets MP=100/100, emits MP & S1579 for `[0,1,2,10]`, schedules `aqua_energy` +5 MP / 3000ms gated by `Alive` & `Generation` |
| `_speed(now)` | `Speed` | `match` | Returns `0` while `ready != nil` |
| `blocked(action, now)` | `Blocked` | `match` | Returns `true` while `ready != nil` |
| `battle_runtime._aquaman_absorbs` | `AbsorbProjectile` | `match` | 96px swept contact during `dash != nil`, ignores non-bullet, checks static wall (unless `ThroughWalls`), water wall, earlier targetable enemy contact (and `IsMapTurret` TargetID rule) |
| `_basic_hit`, `_flight` | `HandleFlight` | `diff` | Go passes `AttackerAP: proj.AttackerAP` and `SourceGeneration: proj.SourceGeneration, HasSourceGen: true`, whereas Python `_basic_hit` omits both `attacker_ap` (uses hit-time `iAttack`) and `source_generation` (uses `self.generation`) |
| `_end_r(now)` | `endR` | `match` | Clears `rWindow`, sets 8000ms CDR-scaled CD on slot 10 (`385401`), removes `385402`/`385412`, emits S1579+S1572 |
| `_release(now)` | `releaseCharge` | `match` | Clears `ready`, removes `CHARGE` buffs, computes `ratio = min(1, elapsed/3000)` and `radius = 120 + 240*ratio` in Decimal, skips `20006/20017/353201`, deals `power * 1.145 * (1 + ratio)` physical, applies `385302`+`385303`, resets slot 2 skill to `385301`, emits CDs + `SyncSpeed` |
| `interrupt(now)` | `Interrupt` | `match` | Clears `ready` only if `!Alive`; clears `dash`, resets `ForcedUntil`, stops motion with `MoveEvent(..., 0, 5)`, removes `385202`; ends `rWindow` if `!Alive`; calls `SyncSpeed` |
| `on_control(source, template, now)` | `OnControl` | `match` | Calls `Interrupt` on `nEffectType` in `{30, 35, 66}` |
| `_event('aqua_energy')` | `OnSpawn` `regenFn` | `match` | Repeats every 3000ms while `Alive && Generation == gen` |
| `_event('aqua_land')` | `Cast` slot 1 timer | `match` | Validates `aq.dash == dash && cur.Alive && cur.Generation == dash.generation`, settles displacement, removes `385202`, emits `385211` skill & 1.35x AoE (<=168px), spawns `385212`, applies `385213`, queues `aqua_whirl` at +1000ms |
| `_event('aqua_whirl')` | `Cast` slot 1 +1000ms timer | `match` | Removes `385212` (`destroyed=true`), deals 1.87x AoE (<=168px), aborts loop if `ar2.Finished()`, pulls non-CC-immune non-stasis living targets to `pos` with `MoveEvent(..., 0, 5)`, applies `385223` |
| `_event('aqua_r_end')` | `Cast` slot 10 +3000ms timer | `match` | Calls `endR` if `aq.rWindow == rw` |
| `_event('aqua_release')` | `Cast` slot 2 +3000ms timer | `match` | Calls `releaseCharge` if `cur.Alive && aq.ready == cast` |
| `_event('aqua_decay')` | `Cast` slot 2 decay timers | `match` | 20 ticks at +250..+5000ms; checks `Alive`, `Generation`, `BuffVersion(385315)`; subtracts `0.05 * MaxHP`, quantizes, removes `385315` if `<= 0`, else updates `Remaining` and queues `Shields` |
| `cast` (slot 2 recast) | `Cast` (slot 2 recast) | `match` | Triggers `releaseCharge` if `aq.ready != nil && req.Slot == 2 && self.Alive && nowMS - aq.ready.begin.AtMS >= 750` |
| `cast` (guards & MP cost) | `Cast` (guards & MP cost) | `match` | Rejects unknown slot (`false`), `Blocked`/`SkillSealed`/CD (`true`), `start == dest` for `0/1/10` (`true`), insufficient MP (`0/20/60/30(0 follow)`) |
| `cast` (slot 0) | `Cast` (slot 0) | `match` | 3-shot cycle, `385111` (1.5x, through_walls, piercing) on 3rd shot, removes `385121`/`385122` on 3rd shot, applies `385121` (`dur=-1`) after 2nd shot |
| `cast` (slot 1) | `Cast` (slot 1) | `match` | 8000ms CD, fixed 480px dash at 960 px/s (`kind=3`), `385202` buff, registers `dash.begin`/`dash.end`, queues `aqua_land` |
| `cast` (slot 10) | `Cast` (slot 10) | `match` | 3-phase cone (168px p0/p1, 192px p2; 180 deg), `1.01 * 1.25^phase`, on `HPLoss > 0`: heals 5%/10% missing HP, +10/+20 MP, 10% bankers-rounded CDR on slots 1 & 2; pushes 36px (p0/p1) or `385423` (p2); self-dashes 36px; opens 3000ms `rWindow` with 500ms lock (`385408`) or calls `endR` |
| `cast` (slot 2 start) | `Cast` (slot 2 start) | `match` | 15000ms CD (`385321`), settles displacement & clears motion, installs `ready`, applies `CHARGE` + `385315` (`MaxHP`) shield + 20 decay timers + 3000ms `aqua_release`, emits `SkillEvent(Ready: 1)` + CDs + `SyncSpeed` |
| (Go interface methods) | `HandlesSlot0Cast`, `IsReady`, `SetBorrowedMode` | `extra-in-go` | Required Go `arena` / `tanks` capability hooks |

---

## 2. Go-vs-Python Findings

### Low
1. **`HandleFlight` passes launch-time `AttackerAP` and `HasSourceGen: true` (`aquaman.go:215-217`)**:
   - Python `aquaman_actions.py:67` calls `self.damage(flight['raw'], now, target=target, basic=True)` without `attacker_ap` or `source_generation`.
   - In `server-go/internal/domain/arena/actor.go`, passing `AttackerAP: proj.AttackerAP` uses launch-time AP for `OnDamage` (reflect/thorns) instead of hit-time `CombatStat(a, "iAttack", nowMS)`, and passing `HasSourceGen: true, SourceGeneration: proj.SourceGeneration` overrides `self.Generation` for `damage_credit` / `LifestealProvider` if Aquaman died and respawned while the bullet was in flight.

---

## 3. Fixes Applied

1. **`server-go/internal/domain/tanks/aquaman.go` (`HandleFlight`)**:
   - Removed `AttackerAP: proj.AttackerAP` and `SourceGeneration`/`HasSourceGen` from `DamageOptions` in `HandleFlight` so `Damage` evaluates hit-time `iAttack` and current `self.Generation`, matching `aquaman_actions.py:67`.
2. **`server-go/internal/domain/tanks/aquaman_parity_test.go`**:
   - Strengthened `ShiftAll` Space charge verification to assert exact `p2.HP` after 750ms shifted recast (`ratio = 0.25`, not clamped `1.0`).
   - Added parity tests covering:
     - Q dash interrupted by silence (`nEffectType=35`/`66`) vs NOT interrupted by root (`nEffectType=36`).
     - Q dash NOT absorbing `ThroughWalls` bullets behind a wall or bullets that hit an earlier enemy first.
     - R miss (immediate 8s cooldown, no `rWindow`), R multi-target hit (double heal, double MP, `0.9 * 0.9` CDR), and R phase 1 push (`cc_immune` vs non-immune).
     - In-flight `385111` bullet after Aquaman death/respawn (applies `385112` root to target, suppresses heal & MP gain because `current == false`).

---

## 4. Shared-File Issues (Deferred to Phase 3)

1. **`server-go/internal/domain/tanks/kakashi.go` (`Interrupt`)**:
   - `KakashiBehavior.Interrupt` (`kakashi.go:616`) does not forward `Interrupt` to active borrowed `sessions` when Kakashi is displaced (`PrepareDisplacement(interrupt=true)`) or hit by Strange stasis `357402` (only `OnControl` forwards to `s.donor.OnControl`). In Python `borrowed_e.py` / `kakashi_borrowing.py`, `KakashiActions.interrupt`? (Note: Python `kakashi_borrowing.py` forwards `on_control` and `on_death`, matching Go unless `interrupt` is also needed). Reported here for Phase 3 audit; no shared file edited.

---

## 5. Known Python Bugs (ADR-0005)

1. **`_release` (`aquaman_actions.py:102-111`) does not break out of its target loop if `self.arena.pk['finished']` becomes true**, unlike `aqua_whirl` (`172-173`) and `slot == 10` (`281-282`). Ported faithfully to Go.
2. **`_release` (`aquaman_actions.py:103`) only excludes `npc_template in (20006, 20017, 353201)`**, not general `map_object` / turrets (`无法对建筑造成伤害` in XML `385301`). Ported faithfully to Go.
3. **`cast` (`aquaman_actions.py:319, 344`) emits `[self._cooldown(10, True), self._cooldown(10)]` in `_end_r` AND another `[self._cooldown(10)]` at the end of `cast`** when R misses or finishes stage 3 (two `S1572` packets for slot 10). Ported faithfully to Go.

---

## 6. Skill Description vs Python Discrepancies

1. **`385101` vs `385401` passive text**:
   - `385401` XML `szDesc` describes a passive granting +10 MP / 3s, triggering `385111` every 3s or after any skill cast, and healing 5% *missing* HP + 10 MP per hit.
   - Python implements `385101` XML `szDesc`: +5 MP / 3s, every 3rd basic attack (`shots == 2`) fires `385111` for 150% physical damage, 0.25s root (`385112`), 3% *max* HP heal per target hit, and +5 MP on hit.
2. **`385111` `szDesc2`**:
   - XML `szDesc2` states "每命中一名敌人都会获得护盾" (gain a shield per enemy hit), whereas Python heals 3% `max_hp` (no shield).
3. **`385211` `szDesc`**:
   - XML `szDesc` says "击飞" (knockup), whereas `385201` and Python pull targets to center and apply `385223` (1s stun).
4. **`385301` & `385321` (`怒啸七海`)**:
   - XML `385301` `iRange=240` and "无法对建筑造成伤害"; Python uses scaling radius `120 + 240 * ratio` (120..360) and only excludes `npc_template in (20006, 20017, 353201)`.
   - XML `385321` mentions 50% MaxHP shield, whereas `385321` is only the recast display skill ID and `385301` grants 100% MaxHP shield.
   - XML `385316` `szBuffDesc` mentions "0.5秒" while `iPersistTime=750` (Python uses 750ms).
5. **`385401` / `385411` / `385421` (`洪流怒戟`)**:
   - XML `iRange` is `144` (`385401`/`385411`) and `168` (`385421`), whereas Python uses `168` for phases 0 & 1 and `192` for phase 2.
   - Python triggers heal, MP gain, and 10% CDR on slots 1 & 2 *per enemy damaged* (not once per swing), pushes targets 36px in phases 0 & 1, dashes Aquaman 36px on all 3 stages, and applies a 500ms R lock (`385408`) between combo stages.
