# Tank Parity Review: `groot` (`10000002`, `GrootActions`)

- **Python oracle**: `server/domain/actions/groot_actions.py` (plus `server/domain/battle/tank_actions.py`, `server/domain/battle/crystal_combat.py`, `server/domain/battle/battle_runtime.py`, `server/domain/bots/bot_ai02.py`)
- **Go implementation**: `server-go/internal/domain/tanks/groot.go`
- **Go tests**: `server-go/internal/domain/tanks/groot_parity_test.go`

## Function Parity Table

| Python (`GrootActions` / `TankActions`) | Go (`GrootBehavior`) | Status | Notes |
|---|---|---|---|
| `SLOTS`, `BORROW_KEYS` | `grootSlots`, inline keys | `match` | `{0: 416100, 1: 416201, 2: 416301, 10: 416401}` |
| `__init__` | `NewGrootBehavior` | `match` | Initializes fields/loans maps |
| `_cooldown` | `CooldownPacket`, `emitCD` | `match` | Encodes `S1572` with `SLOTS[slot]` and owner ID |
| `on_spawn` | `OnSpawn` | `match` | Registers `passiveReadyAt`, syncs CD slots, applies `416101` |
| `on_damage` + `_event('regrowth')` | `OnDamage` + queued closure | `match` | `< 80% HP`, 10s CD, 5% heal, `416102`/`416105` (3000ms), `Cleanse` before `416105`, 3x 2% ticks |
| `interrupt` | `Interrupt` | `match` | No-op while alive; on death clears `drain`, sets slot 10 CD (`8000` with CDR), removes fields (`destroyed=false`) |
| `_borrow` | `borrow` | `diff` | Go keyed `loans` only by `{target.ID, target.Generation}` instead of including `self.Generation` |
| `TankActions.combat_stat` (`stat_loans`) | `StatLoanDelta`, `TargetStatLoanDelta` | `diff` | Go `TargetStatLoanDelta` incorrectly rejected loans when `l.sourceGen != t.self.Generation` (breaks if Groot respawns within 2000ms) |
| `TankActions.update` (`stat_loans` prune) | `Update` | `missing-in-go` | Go never pruned expired entries from `t.loans` |
| `_field_tick` | `fieldTick` | `match` | Allies: `416321/416322/416325`; enemies: `StripDefenses`, `416323/416324`, `movement_mark` |
| `_event('field_open')` | `Cast` slot 2 closure | `match` | Swaps `416301` -> `416311`, 1.95x heal + `416313` to allies, 2.47x energy dmg + `StripDefenses` + `416315` to enemies, queues `field_tick` |
| `_event('field_tick')` | `stepFieldTick` | `match` | Removes `416311` (`destroyed=true`) at `end`, else ticks every 500ms |
| `_event('movement_mark')` | `stepMark` | `diff` | `grootStep.endMS` is a raw `int64` without `arena.Deadline` / `ShiftDeadlines` |
| `_flight` | `HandleFlight` | `match` | `416201` wall/block/explosion (`<=168`, `416202/416203`, object `416204` for 800ms) |
| `_event('drain_tick')` | `Cast` slot 10 closure | `match` | `416411`, `0.42*power` energy dmg (`<=192`), `borrow` + `0.26*power` heal on HP loss, ends at `5000ms` with `416403` removal, `416421`, `8000ms` CDR |
| `cast` | `Cast` | `diff` | 1) Slot 10 initial CD used `SkillCooldown(a, 5000, 10)` instead of fixed `5000`; 2) Slot 1 `FlightProjectile` omitted `Kind: "bullet"` |
| — | `HandlesSlot0Cast` | `extra-in-go` | Required Go `TankActor` interface hook for custom slot 0 energy basic |
| — | `syncCooldownSlots` | `extra-in-go` | Initializes `Cooldowns` map on spawn |

## Go-vs-Python Findings

### High
1. **Slot 10 initial cooldown wrongly scales with CDR (`groot.go:438-440`)**:
   - Python (`groot_actions.py:280`) sets `self.cooldowns[10] = now + 5000` (fixed 5000ms lock-out during the 5s drain; only the post-drain 8000ms cooldown uses `self.skill_cooldown(8000, 10)`).
   - Go (`groot.go:439`) calls `self.SkillCooldown(a, 5000, 10)`, emitting an `S1572` cooldown end of `now + 4000` instead of `now + 5000` under 20% crystal CDR.
2. **Slot 1 `416201` projectile omits `Kind: "bullet"` (`groot.go:460-471`)**:
   - Python (`groot_actions.py:290`) sets `kind='bullet'`.
   - Go omits `Kind: "bullet"`, leaving `proj.Kind == ""`. `Arena.CheckAbsorbed` (`actor.go:3311`) returns `false` immediately whenever `proj.Kind != "bullet"`, preventing `ProjectileAbsorber` behaviors (e.g. Zoro `351401`, Aquaman dash) from intercepting `416201`.

### Medium
3. **`grootStep.endMS` uses raw `int64` and `ShiftDeadlines` is missing (`groot.go:35-38`, `326-334`)**:
   - `grootStep.endMS` is an unregistered `int64` timestamp, and `GrootBehavior` does not implement `ShiftDeadlines(deltaMS int64)`.
   - On `Arena.ShiftAll(deltaMS)` (pause/resume), `mark.end`, `mark.previous`, and queued `stepMark` callbacks shift by `deltaMS`, while `s.endMS` stays unshifted, causing `s.endMS > dueMS-2000` to drop valid pre-pause movement steps. Also fails `arena.ValidateNoUnregisteredTimeFields` whenever a mark with steps is active.
4. **`TargetStatLoanDelta` cancels target stat debuff early on Groot respawn (`groot.go:187-193`)**:
   - Python stores `target.stat_loans[(self.id, self.generation, target.id, target.generation)]` directly on `target` (`groot_actions.py:80-85`) and `target.combat_stat` checks only `link['end'] > now` and `target.has_buff(416415/416416, now)`.
   - Go keys `t.loans` only by `{target.ID, target.Generation}` and `TargetStatLoanDelta` returns `nil` when `l.sourceGen != t.self.Generation`, cancelling the target's active stat reduction early if Groot respawns within 2000ms.
   - `Update` also does not prune expired entries from `t.loans` (unlike `TankActions.update` at `tank_actions.py:1748`).

## Fixes Applied

1. Set `cdMS = 5000` (unscaled) for `slot == 10` in `GrootBehavior.Cast`.
2. Set `Kind: "bullet"` on the `arena.FlightProjectile` created in `GrootBehavior.Cast` for slot 1 (`416201`).
3. Replaced `grootStep.endMS int64` with `end arena.Deadline` and implemented `GrootBehavior.ShiftDeadlines(deltaMS int64)` shifting only unregistered `m.steps[i].end` deadlines (avoiding double-shifting `passiveReadyAt`, `drain.end`, `f.end`, `mark.end`, `mark.previous`, `loan.end`, which are registered with `a.RegisterDeadline`).
4. Keyed `t.loans` by `grootLoanKey{sourceGen, targetID, targetGen}`, removed the `l.sourceGen != t.self.Generation` guard from `TargetStatLoanDelta` (while keeping it in `StatLoanDelta` and sorting keys deterministically), and pruned expired `t.loans` entries in `Update`.
5. Added regression tests in `server-go/internal/domain/tanks/groot_parity_test.go` covering full lifecycle (Slot 0 energy basic, Passive `416101` trigger/cleanse/3x regrowth ticks/10s CD, Slot 1 `416201` projectile `Kind` + `ProjectileAbsorber` + wall explosion + debuffs, Slot 2 `416301` field open + `416313` skill absorb-to-heal + `StripDefenses`/`416315` + `movement_mark` 3-stage/360px 25% true damage + `ShiftAll` pause/resume, Slot 10 `416401` initial 5000ms CD + drain ticks + `borrow` stack & `TargetStatLoanDelta` across Groot respawn + post-drain 8000ms CDR + death `Interrupt`).

## Shared-File Issues

- None found in `actor.go`, `arena.go`, `factory.go`, or `kit_helpers.go` for Groot's kit (`416313`, `416315`/`416323`, `nonBuffedLoanTemplates` `416412`/`416413`/`416415`/`416416`, `DefenseBuff`, `TargetStatLoanProvider`, `StatLoanProvider`, `CooldownPacket`, and `HandleInput`/`executeCast` all match Python's contract).

## Known Python Bugs (ADR-0005)

1. `groot_actions.py:43`: `416105` has `iAspect == '-1'` in `BuffTemplate_table.xml`. Python mitigates this on trigger by calling `self.cleanse(now)` before `self._buff(416105, now, duration=3000)`, but any subsequent cleanse strips Groot's own `416105` speed buff. Preserved faithfully in Go.
2. `groot_actions.py:102-112`, `192`: In `_field_tick`, if an enemy target is in stasis when first visited, `416324` is rejected by `_buff`, yet `mark` is created with `end = now + 2000` and `movement_mark` is queued at `now + 20`. At `now + 20`, `movement_mark` exits permanently due to `not target.has_buff(416324, now)`; if the enemy leaves stasis before `now + 2000`, `field_tick` sees `mark['end'] > now` and does not re-queue `movement_mark`. Preserved faithfully in Go.
3. `groot_actions.py:131-149`: Inside `drain_tick`, `self.alive` is not re-checked mid-loop or before `if now == cast['end']:`, so if Groot dies on the final tick (`now == cast['end']`) from damage reflection, `interrupt` clears `self.drain` and sets slot 10 CD, and then `drain_tick` runs the end block (`remove_buff(416403)`, `_buff(416421)`, sets CD & emits `_cooldown(10)` again). Preserved faithfully in Go.
4. `groot_actions.py:131-135`, `159-161`, `246-251`: `416201` explosion, `416301` field open/tick, and `416401` drain ticks iterate `self.arena.actors.values()` checking only `target.alive` and `target.camp`, hitting stealthed/untargetable enemies. Preserved faithfully in Go.

## Skill Description vs Python Discrepancies

1. **Basic attack `[416100]` 丛林缠绕**: XML `szDesc` says "普通炮弹，基础属性伤害" (no energy damage type listed), while Python (`groot_actions.py:284`) uses `iEgAtk` and `school='energy'`.
2. **Passive `[416101]`/`[416111]` 生命脉动 vs `[416401]` passive text**:
   - `[416101]` XML `szDesc` states 3s duration and 10s CD; `[416401]` XML `szDesc` and `BuffTemplate` `416101`/`416102`/`416105` state 8s periodic trigger whenever not at full HP and 5s duration (`iCoolTime=8000`, `iPersistTime=5000`).
   - Python (`groot_actions.py:28-46`) triggers only in `on_damage` when taking HP loss below `80%` max HP (`fEffectValB=0.8` on `416101`), on a `10000ms` cooldown, and explicitly overrides `416102` and `416105` durations to `3000ms`.
3. **E `[416201]` 爆裂树种**: XML `SkillTemplate` has `iSelectRange=144`, `iFlyRange=480`, `iLifeTime=800` (600 px/s); Python uses `168` explosion radius (`groot_actions.py:250`) and computes speed from `600 * (1 + attr_bonus((37,)))`.
4. **Space `[416301]` 自然领域**:
   - XML `SkillTemplate` has `iSelectRange=168`, whereas `EffectTemplate` `416312..416325` and Python use `264` radius.
   - `EffectTemplate` `416353` has `iEffectUpperType=2, fEffectUpperRate=0.2` (20% max HP cap?), whereas XML `szDesc` and Python deal uncapped `target.hp * 0.25` true damage.
5. **R `[416401]` 野性汲取**:
   - XML `szDesc` says "每次造成伤害将自身恢复26%的生命值" and "降低/提高物理装甲/能量护盾5%以及攻击力5%"; Python (matching `EffectTemplate` `416414` `iAddType=11, fAddVal=0.26`) heals `0.26 * power` (`iEgAtk`) per damaged target per tick, and implements the 5% per-stack steal as flat `stat_loans` snapshots of `iAttack`, `iEgAtk`, `iArmor`, `iEgArmor`.
