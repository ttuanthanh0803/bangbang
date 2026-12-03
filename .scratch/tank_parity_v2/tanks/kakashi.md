# Kakashi (`10000055`, `KakashiActions`) 3-Way Parity Review

- **Python oracle**: `server/domain/actions/kakashi_actions.py`, `server/domain/battle/kakashi_borrowing.py`, `server/domain/battle/borrowed_e.py`, `server/domain/battle/borrowed_e_rules.py`
- **Go implementation**: `server-go/internal/domain/tanks/kakashi.go`
- **Go tests**: `server-go/internal/domain/tanks/kakashi_parity_test.go`

## Function Parity Table

| Python Symbol | Go Symbol | Status | Notes |
|---|---|---|---|
| `SLOTS` | `kakashiSlots` | `match` | `{0: 330100, 1: 330201, 2: 330301, 10: 330401}` |
| `KakashiActions.__init__` | `newKakashiBehavior` | `match` | State fields match; `mp=150` set in `OnSpawn` |
| `KakashiActions._cooldown` / `BorrowedKits.borrowed_slot` | `slotCooldownSpec` / `CooldownPacket` / `emitCD` | `diff` | **Fixed**: when `k.activeBorrow != nil && k.activeBorrow.used`, Go returned `self.CooldownEnd(1)` (Kakashi's 10s copy CD) instead of the donor's slot-1 `end` from `CooldownPacket` / `sess.donorCD1` |
| `KakashiActions._resource` | `OnSpawn` / `AddMP` | `match` | `AddMP(..., false)` matches repo convention |
| `KakashiActions.on_spawn` | `OnSpawn` | `match` | Sets MP 150, buffs `330101..330103`, emits CDs, queues 1000ms regen |
| `KakashiActions.damage_bonus` | `DamageBonus` | `diff` | **Fixed**: added `sess.multiplier` snapshot and `flightMult`/`flightGen` tracking so cross-generation borrowed E projectiles use cast-time `330122` multiplier |
| `BorrowedKits.attr_bonus` / `KakashiActions._queue` (`kakashi_pen`) | `AttrBonus` | `diff` | **Fixed**: track `flightPen` on borrowed E / `donorCastCustom` projectiles so `305201` pen snapshot survives `endDonorRun` until projectile hit |
| `KakashiActions.damage` / `BorrowedE.damage` (`_borrow_hits`) | `OnDamageDealt` | `diff` | **Fixed**: added per-donor-run `(target.ID, target.Generation)` dedupe (`borrowHits`) + `target.NPCTemplateID != 0` guard |
| `KakashiActions._empower` | `empower` | `match` | Applies `330111` + emits slot 0 changed CD |
| `KakashiActions._break_stealth` / `BorrowedKits.break_borrowed_stealth` | `breakBorrowedStealth` / `breakUnchangedStealth` | `match` | Handles `330131, 322201, 305202, 390201` |
| `KakashiActions.is_untargetable` / `BorrowedKits.is_untargetable` | `IsUntargetable` | `match` | Checks `vanish`, `330131` w/o true sight (32), and active donor sessions |
| `KakashiActions.is_area_targetable` / `BorrowedKits.is_area_targetable` | `AreaTargetableWhileUntargetable` / `IsAreaTargetable` | `match` | Stealthed Kakashi remains area-targetable; vanished Kakashi is not |
| `KakashiActions.cc_immune` / `BorrowedKits.cc_immune` | `CCImmune` | `match` | Checks `vanish` and active donor sessions |
| `KakashiActions.damage_immune` / `BorrowedKits.damage_immune` | `DamageImmune` | `match` | Checks `vanish` and active donor sessions |
| `KakashiActions.blocked` / `BorrowedKits.blocked` | `Blocked` | `match` | Checks `ready`, `dash`, `vanish`, and active donor sessions |
| `KakashiActions._speed` / `BorrowedKits._speed` | `SpeedOverride` / `Speed` | `match` | Returns `0` during `ready`/`dash`/`vanish` and `min` across donors |
| `KakashiActions.remove_buff` / `BorrowedKits.remove_buff` | `RemoveBuff` | `match` | Emits slot 0 CD on `330111` removal and delegates `borrowBuffOwners` |
| `KakashiActions._substitute` | `substitute` | `diff` | **Fixed**: set `self.HP = 1` when `lethal=true`, pass `IsNPC: true` and `DurationMS: 0` to `SpawnSummon`, and schedule `wood.CommitHP(0)` at `nowMS+2500` |
| `KakashiActions.prevent_lethal_hit` | `PreventLethalHit` | `match` | Prevents lethal hit, updates shields, calls `substitute(lethal=true)` |
| `KakashiActions.commit_hp` | `OnBeforeCommitHP` | `match` | Intercepts `nextHP == 0` when passive off CD |
| `KakashiActions.on_damage` / `BorrowedKits.on_damage` | `OnDamage` | `match` | Delegates to donor `OnDamage`, breaks `330131` on `HPLoss > 0` |
| `KakashiActions.on_skill_damage` / `BorrowedKits.on_skill_damage` | `OnSkillDamage` | `match` | Delegates to donor, triggers `330403` non-lethal substitute on `HPLoss > 0` |
| `KakashiActions.on_control` / `BorrowedKits.on_control` | `OnControl` | `match` | Delegates to donor (except 10000082), interrupts on 30/35/66 != `330304` |
| `KakashiActions.interrupt` / `BorrowedKits.interrupt` | `Interrupt` | `diff` | **Fixed**: call `borrowFinished` after donor `Interrupt` loop |
| `KakashiActions._end_kamui` | `endKamui` | `match` | Removes objects (`destroyed=blast && i==0`), clears `330304/330305/330307/330308/330310`, blasts 192px `3.39 * power` |
| `KakashiActions._event` (`kakashi_regen`, `kakashi_ready`, `kakashi_thunder`, `kakashi_open`, `kakashi_field`, `kakashi_heal`, `kakashi_dash`) | `OnSpawn` + `Cast` closures | `diff` | **Fixed**: rounded `cStart` in `kakashi_ready` and `p` in `dashStepFn` knockback to match Python `position_at` |
| `BorrowedKits.cast_borrowed` | `castBorrowed` | `diff` | **Fixed**: enforce base `Blocked` check (`stun`/`charm`/`stasis`/`disarm`) even when `k.activeBorrow != nil`; snapshot `sess.multiplier` and `flightPen`/`flightMult` |
| `KakashiActions.cast` | `Cast` | `diff` | **Fixed**: emit `k.emitCD(a, self, 0, true)` when `donorCastCustom` acts for 10000051/10000077; record `flightPen` for borrowed basic shots |
| `BorrowedKits.update` | `Update` | `diff` | **Fixed**: prune stale `flightPen`/`flightMult`/`flightGen` entries |
| `TankActions._flight` / `BorrowedKits.reflect_projectile` | `HandleFlight` / `AbsorbProjectile` | `diff` | **Fixed**: call `borrowFinished` after donor `HandleFlight` |
| `BorrowedKits.on_death` | `OnDeath` | `match` | Clears `activeBorrow`, `borrowBuffOwners`, notifies used donors |
| `KakashiWood` | `KakashiWoodBehavior` | `diff` | **Fixed**: added `SpeedOverride() (0, true)` matching `StrangeShadow`; spawned with `IsNPC: true` and `CommitHP(0)` expiry |

## Go-vs-Python Findings

### High
1. **`slotCooldownSpec` used Kakashi's copy CD instead of donor's CD when `activeBorrow.used == true`** (`kakashi.go:183-192`):
   In Python `borrowed_slot`, when `view._session['used']` is true, `view.native_slot(1)` returns the donor's own slot-1 cooldown end (e.g., ThuyTinh's water-wall recast lock `begin + 1000`, Strange's shadow recast lock, or donor's `donorCD1`). Go ignored the end in `CooldownPacket` and returned `self.CooldownEnd(1)` (Kakashi's 10s copy CD).
2. **`castBorrowed` skipped base `Blocked` checks when `k.activeBorrow != nil`** (`kakashi.go:925`):
   `if k.activeBorrow == nil && self.Blocked(a, "attack", nowMS)` allowed Kakashi to cast a copied E while stunned (`30`), charmed (`62`), in stasis, or disarmed (`320311`), whereas Python `cast_borrowed` unconditionally checks `TankActions.blocked(self, 'attack', now)`.
3. **`KakashiWood` spawn & expiry mismatch** (`kakashi.go:522-556`, `1387-1419`):
   - `SummonConfig` omitted `IsNPC: true` (Python `npc_template=20003` treats wood as NPC in `team_visible`, `occupied_other_actors`, guild checks).
   - `DurationMS: 2500` caused `SpawnSummon` to call `ar.RemoveActor(id)` instead of `wood.CommitHP(0)` (`kakashi_wood_end`), skipping `CommitHP`, `OnTargetDeath`, and `S1605` on expiry.
   - `substitute(lethal=true)` did not set `self.HP = 1` before `Cleanse`/`SpawnSummon` (causing `PreventLethalHit`'s `CommitHP(1)` to emit a spurious `S1605` combat-text delta for the prevented hit).
4. **Borrowed E `305201` pen snapshot & `330122` multiplier snapshot lost for standard projectiles** (`kakashi.go:308-331`, `998-1005`, `1060-1102`):
   For borrowed E projectiles where `s.donor.HandleFlight` returns `false` (and `actor.go` handles flight damage after `endDonorRun` clears `k.borrowPen`), or `donorCastCustom` (`10000051`/`10000077`/`10000104`), `AttrBonus(34)` fell back to live `self.HasBuff(305201, nowMS)` instead of the cast-time pen snapshot. Similarly, `DamageBonus` lacked `sess.multiplier` / `flightMult` for cross-generation borrowed hits.
5. **Missing per-donor-run `_borrow_hits` passive dedupe** (`kakashi.go:333-346`):
   In Python `BorrowedE.damage`, Kakashi's passive (`+10 MP` and `+1 stack 330122`) triggers at most once per `(target.id, target.generation)` within a single donor `run(...)`. Go triggered `OnDamageDealt` on every hit in a multi-hit donor run. Also `OnDamageDealt` checked `target.IsNPC || target.IsSummon` without `target.NPCTemplateID != 0`.

### Medium
6. **`Interrupt` and `HandleFlight` missing `borrowFinished` check** (`kakashi.go:693-700`, `787-796`):
   Python `BorrowedE.run` invokes `_borrow_finished` after every donor hook, including `interrupt` and `_flight`. Go omitted `borrowFinished` in `Interrupt` and `HandleFlight`, leaving `k.activeBorrow` stuck until the next `Update` tick when a donor ready/dash was interrupted.
7. **`donorCastCustom` for `10000051`/`10000077` missing `S1579` (`emitCD(..., 0, true)`)** (`kakashi.go:1063-1067`):
   Python returns `[self._cooldown(0, True)]` when a borrowed basic cast acts, emitting `S1579` when `id == 1`. Go only emitted `S1572` for `10000051`/`10000077`.

### Low
8. **Unrounded `PositionAt` in `kakashi_ready` and `dashStepFn` knockback** (`kakashi.go:1277`, `1230`):
   Python `position_at(now)` always returns rounded integer coordinates; Go used raw `float64` `PositionAt`.

## Fixes Applied
1. **`slotCooldownSpec`** (`kakashi.go`): When `k.activeBorrow != nil && k.activeBorrow.used`, temporarily swap slot-1 cooldown to `sess.donorCD1` and query `sess.donor.CooldownPacket(a, self, 1, nowMS)` to extract both donor skill ID and donor cooldown/recast-lock `end`, falling back to `donorCD1`.
2. **`castBorrowed`** (`kakashi.go`): Enforce `baseAttackBlocked(a, self, nowMS)` (stun/charm/stasis/dracula/caocao/disarm) even when `k.activeBorrow != nil`.
3. **`substitute` & `KakashiWoodBehavior`** (`kakashi.go`):
   - Set `self.HP = 1` when `lethal == true` prior to `Cleanse`/`SpawnSummon` (avoiding spurious negative `S1605` delta on `PreventLethalHit`).
   - Pass `IsNPC: true` and `DurationMS: 0` to `SpawnSummon`, and queue `wood.CommitHP(0)` at `nowMS+2500` matching `kakashi_wood_end`.
   - Set `self.LastSpeed = 0` in `KakashiWoodBehavior.OnSpawn` and implement `SpeedOverride() (0, true)` (matching `StrangeShadow.sync_speed` and avoiding spurious `50353` speed-lock buff on the wood summon).
4. **Borrowed E flight snapshots & per-run passive dedupe** (`kakashi.go`):
   - Added `runDonor`, `snapshotProjectileIDs`, `recordNewBorrowedProjectiles`, `flightPen`, `flightMult`, `flightGen`, and `borrowDamageMult` so `305201` pen and cross-generation `330122` multiplier snapshots survive `endDonorRun` for standard/custom borrowed projectiles (including `donorCastCustom` 51/77/104).
   - Added `inBorrowRun` + `borrowHits` dedupe in `OnDamageDealt` (matching `BorrowedE.damage`'s `_borrow_hits` per-run dedupe) and `target.NPCTemplateID != 0` guard.
   - Pruned finished projectile IDs in `Update`.
5. **`Interrupt` & `HandleFlight`** (`kakashi.go`): Call `k.borrowFinished` after donor execution in both `Interrupt` and `HandleFlight`.
6. **`Cast` (`donorCastCustom`)** (`kakashi.go`): Emit `k.emitCD(a, self, 0, true)` when `donorCastCustom` acts for `10000051`/`10000077` (matching Python `[self._cooldown(0, True)]`).
7. **`kakashi_ready` & `dashStepFn`** (`kakashi.go`): Round `cStart` and knockback origin `p` via `ptFromInt(intPoint(...))` matching Python `position_at`.
8. **Regression tests** (`kakashi_parity_test.go`): Added `TestKakashiNativeKitDashThunderKamuiSubstituteAndWoodLifecycle` and `TestKakashiBorrowedCooldownEndStunGuardAndCustomScatterCD`, and verified `TestGoldenDiffAllM2Scenarios/kakashi_10000055`.

## Shared-File Issues (Deferred)
1. **`server-go/internal/domain/arena/actor.go:3490` (`HandleInput` for `MsgCBattleSkill`)**: `SkillSealed` is checked before `executeCast`, so an external silence applied after `1000ms` of Kamui would block Kamui cancel (`330311`), whereas Python `KakashiActions.cast` handles Kamui cancel before `skill_sealed`.
2. **`server-go/internal/domain/arena/actor.go:3497` (`HandleInput` for `MsgCBattleSkill`)**: `Start` truncates `pos.X`/`pos.Y` with `int(...)` instead of `pycompat.Round`.
3. **`server-go/internal/domain/tanks/borrowed_e_rules.go:336-339` (`borrowedBasicActive`)**: When `tmpl` is not present in `k.borrowBuffOwners`, Go returns `true` instead of `false`, whereas Python requires `self.borrow_buff_owners.get(t) == view._session['serial']`.
4. **`server-go/internal/domain/tanks/borrowed_e_rules.go:320-326` (`isDonorPending`)**: Checks all `bullet` projectiles owned by `self.ID` in `sess.generation` rather than only projectiles belonging to that donor executor (could match an unrelated `330100` basic projectile).
5. **`server-go/internal/domain/tanks/borrowed_e_rules.go:247-285` (`donorCastCustom`)**: Emits `emitCD(..., 0, false)` for `51`/`77` and omits `Context` pen on `ShootOptions` (mitigated in `kakashi.go`).

## Known Python Bugs (ADR-0005)
1. **`borrowed_e.py:164-169`**: `_borrow_hits` is scoped to a single `run(...)` call, so multi-tick projectiles (`_flight`) reset `_borrow_hits` per tick while multi-hit synchronous bursts share one set; ported faithfully in Go via per-run `borrowHits` map.
2. **`kakashi_borrowing.py:168`**: Buff `330203` (`nEffectType=49`, "cannot crit") is applied with `duration=-1` on first E copy and is never removed when the borrowed E is consumed, lasting until death; ported faithfully.

## Skill Description vs Python Discrepancies
1. **`[330141]` 雷遁**: XML `szDesc` contains stale Kirito "四方斩" text (physical damage + 1s root + lifesteal/pen stacks). Python `330141` is Kakashi's empowered basic ("雷遁术" triggered by `330111`): blinks up to 300px, vanishes 500ms, deals `100% iEgAtk` **true damage** (`school='true'`, `basic=True`) in 120px radius, and stuns (`330145`) for `0.25s`.
2. **`[330201]` 秘忍瞳术**: XML `szDesc2` states copying grants a short attack bonus stackable up to 2 times, and `szDesc` omits the `330203` no-crit debuff. In Python, copying/casting borrowed E grants `330111` (empowered basic `330141`), while the +10% damage buff (`330122`, max 5 stacks, 5s) comes from landing non-basic skill damage (`OnDamageDealt`).
3. **`[330301]` 神威空间**:
   - XML says "almost immune to all physical and energy damage"; Python `330305` grants 99% reduction to physical/energy AND **100% immunity to true damage**.
   - XML says Kakashi recovers "75% of HP per second"; Python heals `0.75 * iEgAtk` per second (at +1s, +2s, +3s).
   - XML omits the 50ms ready + 250ms open windups and the 1.0s minimum lock (`330308`) before recast `[330311]` is allowed.
4. **`[330401]` / `[330411]` 雷切之刃**:
   - XML `szDesc` says passive skills deal "an extra 50% true damage" and each stack of `330122` boosts Attack by 10%. Python does **not** deal extra 50% true damage on skill hits (matching `szDesc2` and `[330101]`), and `330122` is a `DamageBonus` multiplier (`1 + 0.1 * stacks`) rather than an Attack stat buff.
   - XML says "every skill cast" switches basic attack to `330141`; Python only grants `330111` on E copy, borrowed E cast, Space (`330301`), and R (`330401`), not Space cancel (`330311`) or Substitute (`330101`).
   - XML does not clarify that R's 2s reactive Substitute (`330403`) does not cleanse and does not consume/start the 30s lethal passive cooldown.
