# Tank Parity Report: transformer (10000049, TransformerActions)

## Metadata
- **Tank**: `transformer` (`tank_id=10000049`, `TransformerActions`)
- **Python Oracle**: `server/domain/actions/transformer_actions.py` (plus `server/domain/battle/tank_actions.py`, `server/domain/battle/battle_runtime.py`, `server/domain/battle/crystal_combat.py`, `server/domain/battle/battle_levels.py`, `server/domain/bots/bot_ai13.py`)
- **Go Implementation**: `server-go/internal/domain/tanks/transformer.go`
- **Go Tests**: `server-go/internal/domain/tanks/transformer_parity_test.go`
- **Status**: `clean` (0 Go-vs-Python bugs in `transformer.go`; expanded `transformer_parity_test.go` with full Python-oracle lifecycle, reaction, interrupt, and `ShiftAll` regression coverage)

---

## Function Parity Table

| Python (`TransformerActions`) | Go (`TransformerBehavior`) | Status | Notes |
|---|---|---|---|
| `SLOTS` (`{0: 324100, 1: 324201, 2: 324301, 10: 324401}`) | `transformerSlots` | `match` | Exact IDs and slots |
| `__init__` | `NewTransformerBehavior` / `Init` | `match` | `ready=nil`, `rCount=2`, `rNextCharge` inactive & registered |
| `_cooldown(slot)` | `CooldownPacket` / `emitCD` | `match` | Always emits `S1572` (`<IBbQQI`, 26B) with `rCount`/`rNextCharge` on slot 10 and `-1`/`0` on other slots |
| `on_spawn(now)` | `OnSpawn` | `match` | Registers `&t.rNextCharge`, syncs R charges, applies `324101` |
| `_speed(now)` | `SpeedOverride` | `match` | Returns `0` while `ready != nil` |
| `blocked(action, now)` | `Blocked` | `match` | Returns `true` while `ready != nil`, else delegates to `BaseBehavior.Blocked` |
| `interrupt(now)` | `Interrupt` | `match` | Clears `ready`, emits `S1583` (`<II`), calls `SyncSpeed` |
| `update(now)` | `Update` | `match` | Interrupts `ready` when `SkillSealed`; loops `rNextCharge <= nowMS` up to 2 charges with `SkillCooldown(6000, -1)`, syncs & emits `S1572` |
| `_passive(now, generation)` | `passive` | `match` | Checks `Alive && gen == Generation` (and `TankID` guard for Kakashi borrowed E), applies `324111` + `324112` |
| `_reaction(target, now, slot, generation)` | `reaction` | `match` | Consumes `324402` (on E) or `324203` (on R) from `self.ID`, applies `324411` (1s stun), deals `0.15 * MaxHP` energy dmg, applies `324413` (+50% Space dmg mark) |
| `_hit(target, slot, power, generation, now)` | `hit` | `match` | `2.12*power` (E) / `1.92*power` (R) energy dmg, `_reaction`, applies `324202/324203` or `324402/324403/324404`, reduces E CD by `1200ms` & R charge by `900ms` on slot 10, calls `passive` |
| `on_bullet_hit(flight, target, now)` | `OnBulletHit` | `match` | `324201`: splashes all alive enemy actors within `144`px of `target.PositionAt(nowMS)` |
| `_flight(flight, now)` | `HandleFlight` | `match` | `324401`: delegates to `piercingStep(..., true, 84.0, ...)` matching `BattleArena` water-wall + Aquaman-absorb + `(hit, id)` tiebreak + `ProjectileBlocked` |
| `_event('transformer_ready')` | `Cast` queued `nowMS+100` closure | `match` | Checks `t.ready == cast && cur.Alive`, clears `ready`, emits `S1564` `SkillEvent(ready=0)`, adds `324301` scene object (slot 2) or `Shoot(..., ThroughWalls: true, Raw: 0, Power: cast.power)` (slots 1/10), `SyncSpeed` |
| `_event('transformer_beam')` | `Cast` queued `dueMS+1000` closure | `match` | `RemoveObject(id, true)`, iterates alive enemies within `192`px of `cast.dest`, deals `(2.5*power + 0.15*MaxHP)` (* `1.5` if `324413` from `c2.ID`), applies `324313`, calls `passive` |
| `cast(slot, start, dest, target_id, now)` | `Cast` | `match` | Guards (`SLOTS`, `Blocked`, `SkillSealed`, CD, `Inside`, `slot!=2 && start==dest`, `slot==10 && rCount==0`, `slot==2 && dist>960`), `iEgAtk` power, slot CDs (`FireIntervalMS`, `8000`, `20000`, `3000` exempt from CDR), slot 0 energy basic, slot 10 charge consume + `6000` CDR refill, `PrepareDisplacement(..., false, false)`, `100ms` windup + `ready=1` skill event + `SyncSpeed` |
| — | `HandlesSlot0Cast` | `extra-in-go` | Required Go `arena.TankActor.executeCast` hook returning `true` so rejected slot 0 casts do not fall back to generic physical basic attack |
| — | `IsReady` | `extra-in-go` | Exposes `t.ready != nil` for `arena` / test inspection |
| — | `syncRCharge` / `emitCD` | `extra-in-go` | Keeps `Cooldowns.Get(10).Charges` / `NextCharge` synchronized with `rCount` / `rNextCharge` and emits `S1572` |

---

## Go-vs-Python Findings

No Go-vs-Python logic discrepancies were found in `server-go/internal/domain/tanks/transformer.go`.

All 8 parity criteria checked cleanly:
1. **Math/Rounding/Decimal**: Uses `a.DecCtx` (`prec=60`, `ROUND_HALF_UP`) for `2.12`, `1.92`, `2.5`, `0.15`, `1.5`, `CombatStat(iEgAtk)`, `FireIntervalMS`, `SkillCooldown`, and float64 Euclidean `geometry.Dist` for `960`, `144`, `192`, `84`.
2. **Iteration Order**: `OnBulletHit`, `transformer_beam`, and `piercingStep` iterate via `a.ActorsInOrder()`; `piercingStep` breaks ties by `(frac, target.ID)`.
3. **Timers & Deadlines**: `t.rNextCharge` is `arena.Deadline` registered in both `Init` and `OnSpawn`, mirrored to `Cooldowns[10].NextCharge` and shifted on `ShiftAll`. Windup (`+100ms`) and beam (`+1000ms`) use `a.Queue`, shifted by `Arena.ShiftAll`.
4. **Packet Formats**: `CooldownPacket` always emits `S1572` (`<IBbQQI`, 26B); `Interrupt` emits `S1583` (`<II`, 8B); `Cast` emits `SkillEvent(Ready: 1)` then `SkillEvent(Ready: 0)` after 100ms; Space adds/removes scene object `324301` (`S1556` / `S1564` `Removed`).
5. **Target Filtering & Guards**: `HandlesSlot0Cast() == true` blocks physical fallback; `Cast` allows `start == dest` only on slot 2; E splash and Space beam match Python's `alive && camp != self.camp && dist <= R` predicate (no extra `IsAreaTargetable` filter), while R flight uses `IsUntargetable`.
6. **Interrupt/Death/Cleanup**: Death/stun/silence during 100ms windup calls `Interrupt`, clears `ready`, emits `S1583`, and unlocks speed via `SyncSpeed`. Space beam after `AddObject(324301)` continues to detonate even if caster dies before `+1000ms`, while skipping `passive` via `self.Alive && gen == self.Generation`.
7. **Buff Lifecycle**: Passive `324101` on spawn; `324111`/`324112` stack up to 3 (`5s`, `+10%` energy shield pen & `+10%` speed per stack); reactions consume `324402`/`324203` only from `self.ID` and apply `324411` + `324413`.
8. **Cross-Package Wiring**: `factory.go` wires `10000049 -> NewTransformerBehavior()`; `borrowed_e_rules.go` disables `_passive` via `self.TankID != 0 && self.TankID != 10000049` guard; `profiles_ai01_20.go` matches `bot_ai13.py` (`324203`, `324402`, `324413`).

---

## Fixes Applied

None required in `server-go/internal/domain/tanks/transformer.go`.

Expanded `server-go/internal/domain/tanks/transformer_parity_test.go` with full-lifecycle `arena.HandleInput` tests verified directly against the Python oracle (`BattleArena`):
- `TestTransformerParityChargesCrystalCDRAndIsReady` (existing)
- `TestTransformerParityFullComboVsPythonOracle` (C510 basic, C503 E, C503 R -> R-on-E reaction, C503 Space with `324413` 1.5x amp, passive 3-stack buff expiry/penetration, exact Python HP/buff/CD assertions)
- `TestTransformerParityEReactionOnRAndSpaceSurvivalVsPythonOracle` (R -> E reaction within 1s, Space non-lethal damage vs Hulk, exact Python HP/buff assertions)
- `TestTransformerParityInterruptsDeathBeamAndShiftAll` (silence interrupt in `Update`, death interrupt emitting `S1583`, Space beam still detonating after caster death without granting passive stacks, `start == dest` rejection on slot 0/1/10 vs allowed on slot 2, `ShiftAll` pause/resume shifting `rNextCharge`, windup, beam, and cooldowns)

---

## Shared-File Issues (Deferred to Phase 3)

None discovered for `transformer`.

---

## Known Python Bugs (ADR-0005)

1. **`cooldowns[1]` updated even when slot 1 was never on cooldown / already expired**: In `TransformerActions._hit` (`slot == 10`), `self.cooldowns[1] = max(now, self.cooldowns[1] - 1200)` sets `cooldowns[1]` to `now` if slot 1 was `0` or expired, rather than leaving it `0`. Ported faithfully in Go (`self.SetCooldown(1, 324201, max64(nowMS, self.CooldownEnd(1)-1200))`).
2. **E splash (`on_bullet_hit`) & Space beam (`transformer_beam`) ignore `is_area_targetable()`**: Both check only `alive`, `camp != self.camp`, and Euclidean radius (`144` / `192`), unlike `is_area_targetable()` kits. Ported faithfully in Go.
3. **`324413` not consumed on Space hit**: `transformer_beam` checks `has_buff(324413, now)` without removing `324413`. Ported faithfully in Go.

---

## Skill Description vs Python Discrepancies

1. **Passive `[324101] 枪炮专家` (`SkillTemplate_table.xml` & `BuffTemplate_table.xml`)**:
   - `324101` `szDesc` says *"ignore 6% energy shield, max 5 stacks"* (30%) and `szDesc2` says *"increase attack power, max 3 stacks"*.
   - Actual implementation (matching `BuffTemplate 324111`/`324112` and `[324401]` `szDesc`): grants `324111` (+10% energy shield penetration per stack) and `324112` (+10% movement speed per stack), both max 3 stacks for 5 seconds.
2. **E `[324201] 电磁冲击弹` building damage & reaction window**:
   - `szDesc` says *"25% reduced damage to buildings"* (`EffectTemplate 324201` `nBuildingAmend=75`); Python/Go do not apply building damage reduction.
   - `szDesc` says reaction triggers *"while enemy is slowed by [吸能激光炮]"* (2s slow `324404`), whereas reaction mark `324402` has `iPersistTime=1000` (1s), so E-on-R reaction only triggers within 1s.
3. **Space `[324301] 聚能光束炮` center scaling, HP cap & building damage**:
   - `szDesc` says *"50% reduced damage to buildings"* (`nBuildingAmend=50`), `szDesc2` says *"higher damage closer to center"*, and `EffectTemplate 324312` has `fEffectUpperRate=0.3`. Python/Go deal flat `2.5 * iEgAtk + 0.15 * target.max_hp` uniformly across the 192px radius with no building penalty or HP-damage cap.
4. **R `[324401] 吸能激光炮` select range & HP cap**:
   - `SkillTemplate` has `iSelectRange=600` vs `iRange=720` / `iFlyRange=720`, and `EffectTemplate 324412` has `fEffectUpperRate=0.2`. Python/Go allow aiming anywhere and fire to `iFlyRange=720` with uncapped `0.15 * target.max_hp` reaction damage.
