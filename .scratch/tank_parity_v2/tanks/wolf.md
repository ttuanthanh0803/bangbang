# Wolf (`tank_wolf`, `10000040`, `WolfActions`) — 3-Way Logic Parity Report

**Oracle:** `server/domain/actions/wolf_actions.py` (`WolfActions`) + `server/domain/battle/tank_actions.py` + `server/domain/battle/melee_common.py` + `server/domain/battle/borrowed_e_rules.py` (`wolf_hit`)  
**Go Implementation:** `server-go/internal/domain/tanks/wolf.go` (`WolfBehavior`)  
**XML Reference:** `TankBaseTemplate_table.xml` (`10000040`), `SkillTemplate_table.xml` (`314100`, `314101`, `314201`, `314211`, `314301`, `314401`), `BuffTemplate_table.xml` (`314101..314104`, `314112`, `314121..314122`, `314202`, `314212..314213`, `314303..314305`)

---

## Function Parity Table

| Python (`wolf_actions.py`) | Go (`wolf.go`) | Status | Notes |
|---|---|---|---|
| `SLOTS`, `__init__` | `wolfSlots`, `NewWolfBehavior`, `Init`, `syncRSlot`, `ShiftDeadlines` | `match` | `rCount=2`, `rNextCharge`, `passiveReadyAt`, `counterReadyAt` registered; `dash.previous` & `taunts[*].end` shifted in `ShiftDeadlines`. |
| `_cooldown` | `CooldownPacket`, `emitCD` | `match` | Slot 10 preserves `rCount` and `rNextCharge`; other slots send `-1` count and `0` nextCharge. |
| `on_spawn` | `OnSpawn` | `match` | Clears passive/counter ICDs, registers deadlines, syncs slot 10, applies `314101..314104`. |
| `update` | `Update` | `match` | Refills R charges at `self.SkillCooldown(a, 8000, -1)` and emits `S1572` per refill. |
| `blocked` | `Blocked` | `match` | Returns `true` while `dash != nil` or `BaseBehavior.Blocked`. |
| `_end_dash` | `endDash` | `match` | Clears `dash`, snaps `Position`, clears `Motion`, sets `ForcedUntil`, emits `MoveEvent(0,5)`, `BlownBullets`/`ExpiredBullets`, removes `314202`. |
| `_end_taunt` | `endTaunt` | `match` | Checks `targetGeneration`, `BuffSource(314303)`, `BuffVersion(314303)`, removes `314303..314305`, stops only matching `cast.motion`. |
| `interrupt` | `Interrupt` | `match` | Ends active dash; if `!self.Alive`, ends all active taunts deterministically via `ActorsInOrder()`. |
| `_hit` (+ `wolf_hit`) | `hit` | `match` | `t.borrowed` uses `wolf_hit` (`SkipPassive: true` on `ownRatio` true damage). Native computes `vamp = 0.25 + 0.25*missing/max_hp` (skills) or `0.25` (basic), triggers 5% target HP true dmg + `314112` on skill HP loss (250ms ICD, bypassed by `space`). Defensive `MaxHP > 0` check to be added. |
| `_r` | `castR` | `match` | Emits `314401` skill scene, loops `areaEnemyTargets` with live distance `<= 168`, calls `hit(..., ownRatio="0.05", reflected=reflected)`. |
| `on_basic_damage` | `OnBasicDamage` | `match` | Guards `borrowed`, `Alive`, 250ms `counterReadyAt` ICD (set before 25% RNG roll), queues `castR(..., reflected=true)` at `+50ms`, applies `314121`, `314122`. |
| `_taunt` | `taunt` | `match` | Checks `CCImmune`, applies `314303/314304/314305` with `duration=3000`, calls `PrepareDisplacement(..., true, false)`, initializes `wolfTaunt`, runs `stepTaunt`. |
| `_taunt_step` | `stepTaunt` | `diff` | Sets `a.ActiveCaster = tgt` before `tgt.Behavior.Cast(...)` directly, suppressing `S1572` slot-0 cooldown packets on taunted tanks checking `a.ActiveCaster != self`; also lacks `HandlesSlot0Cast()` fallback if a taunted tank does not handle slot 0 in `Cast`. `wolfCanForcedBasicAttack` duplicates `tgt.Blocked` while omitting World Boss `10200994` and `populateXMLCache`. |
| `_flight` | `Cast(0)` + `OnBulletHit` + `FlightStep` | `match` | `314100` sets `Lifesteal: 0.25` in `ShootOptions`; `FlightStep` checks `SourceGeneration == t.Generation` and `RestoreHP` checks `t.Alive`. |
| `_event('wolf_dash')` | `stepDash` | `match` | Swept `ActorContact` over `[previous, dueMS]`, tie-break `(f, tgt.ID)`, `StopPositionAt`, `EncodeStopMove`, `endDash(hit=true)`, `hit(1.67*power, "0.05")`, `314212/314213`, `314211` skill scene. |
| `cast` | `Cast` + `HandlesSlot0Cast` | `match` | Slot validation, `start == dest` check on 0/1, `rCount == 0` check on 10, `SetCooldown`, slot 0/1/2/10 execution, `emitCD` when outside `executeCast`. |

---

## Go-vs-Python Findings

### High
1. **`stepTaunt` suppresses taunted tank's `S1572` cooldown packet (`wolf.go:414-438`)**
   - Python (`wolf_actions.py:240`) calls `target.cast(0, pos, dest, self.id, now)` directly, which always returns `[..., self._cooldown(0)]` (`S1572`).
   - Go (`wolf.go:419-432`) sets `a.ActiveCaster = tgt` and `a.CurrentSlot = 0` before calling `tgt.Behavior.Cast(...)` directly (without `executeCast`). Most tank behaviors (e.g., Gundam, IronMan, Kurumi, Noel, Pumpkin, Elsa, Songoku, etc.) skip emitting `S1572` inside `Cast` when `a.ActiveCaster == self` because they expect `executeCast` to emit `CooldownPacket` afterwards. Consequently, taunted enemy tanks fire forced basic attacks without emitting `S1572`.
   - Fix: Set `a.ActiveCaster = nil` (while keeping `a.ForcedBasicActor = tgt.ID`, `a.CurrentSlot = 0`, `a.DamageContextID = 0`) when invoking the taunted target's forced basic cast so `a.ActiveCaster != tgt` holds and every tank emits its `S1572` packet.

### Medium
2. **`stepTaunt` lacks slot-0 fallback for behaviors without `HandlesSlot0Cast` (`wolf.go:426-433`)**
   - If a taunted non-NPC actor uses a behavior whose `Cast(0)` returns `false` and does not implement `HandlesSlot0Cast() == true` (e.g., `arena.BaseBehavior`), `stepTaunt` silently drops the forced basic attack instead of executing the default slot-0 basic shot + cooldown packet.
   - Fix: If `!tgt.Behavior.Cast(...)` and `tgt` does not report `HandlesSlot0Cast() == true`, check `!tgt.Blocked(a, "attack", nowMS) && !tgt.SkillSealed(a, 0, nowMS) && nowMS >= tgt.CooldownEnd(0)` and perform the default slot-0 `Shoot` + `SetCooldown` + `CooldownPacket` emission.

### Low
3. **`wolfCanForcedBasicAttack` duplicates `TankActor.Blocked` inconsistently (`wolf.go:345-368`)**
   - `wolfCanForcedBasicAttack` re-implements `TankActor.Blocked(a, "attack", nowMS)` while missing the World Boss `10200994` check and `populateXMLCache` for uncached EffectType-62 buffs. Since `a.ForcedBasicActor = tgt.ID` is already set and `actor.go:1068-1085` already exempts `314304` when `ForcedBasicActor == t.ID`, calling `!tgt.Blocked(a, "attack", nowMS)` directly is exact and eliminates duplicated logic.
4. **`hit` missing defensive `self.MaxHP > 0` guard (`wolf.go:244-250`)**
   - Guard `self.MaxHP != nil && self.MaxHP.Sign() > 0` before `a.DecCtx.Quo(ratio, num, self.MaxHP)` to prevent division-by-zero in synthetic unit setups.

---

## Fixes Applied
- `server-go/internal/domain/tanks/wolf.go:389-433` (`stepTaunt`): Set `a.ActiveCaster = nil` (instead of `tgt`) during forced basic attack dispatch so taunted tanks checking `a.ActiveCaster != self` emit their `S1572` slot-0 cooldown packet matching Python `target.cast(0, ...)`; replaced duplicated `wolfCanForcedBasicAttack` with `!tgt.Blocked(a, "attack", nowMS)` while `a.ForcedBasicActor = tgt.ID`; added `HandlesSlot0Cast()` fallback for behaviors that do not override slot 0.
- `server-go/internal/domain/tanks/wolf.go:244` (`hit`): Added defensive `self.MaxHP != nil && self.MaxHP.Sign() > 0` check before dividing `0.25 * missing` by `self.MaxHP`.
- `server-go/internal/domain/tanks/wolf_parity_test.go`: Expanded regression tests (`TestWolfParityChargesCrystalCDRAndDeadlines`, `TestWolfParityBasicLifestealMissingHPDefenseAndCounterR`, `TestWolfParityDashContactInterruptAndShiftAll`, `TestWolfParitySpaceTauntForcedBasicCooldownAndDeathEnd`) covering basic/skill lifesteal, `314101` missing-HP defense, `OnBasicDamage` 25% counter-R + `reflected` loop prevention, E dash contact/interrupt/`ShiftAll`, Space taunt pull/forced-attack `S1572`/BaseBehavior fallback/death cleanup/respawn, and R charges/CDR.
- Verification: `gofmt -l` clean; `go test -v ./internal/domain/tanks -run "TestWolfParity|TestGoldenDiffAll81M6Tanks/10000040_WolfActions"` passed (all 5 tests).

---

## Shared-File Issues (Deferred to Phase 3)
- `server-go/internal/domain/tanks/timegoddess.go`: TimeGoddess's summon (`389401`) defines `taunt_attack` in Python (`server/domain/actions/timegoddess_actions.py:294`), which is not yet implemented as `TauntAttack` on the summon behavior in `timegoddess.go` (outside `wolf.go` edit boundary).
- `server-go/internal/domain/arena/actor.go:1012, 1078, 1114, 2227, 2790`: Verified `314101` (`DefenseBuff`, basic damage reduction up to 60%, `OnBasicDamage` reflected skip) and `314303`/`314304` (`SkillSealed`, `ForcedBasicActor` exemption) match Python `tank_actions.py`.

---

## Known Python Bugs (ADR-0005)
1. **Space bypasses `passive_ready_at` and grants `314112` even on 0 HP loss / immune target (`wolf_actions.py:127-143`)**: `bonus = space or not basic and lost and current and now >= self.passive_ready_at` forces `bonus = True` when `space=True`, setting `passive_ready_at = now + 250` and applying `314112` (+50% speed) even if the target was damage-immune or absorbed the entire hit with a shield. Ported faithfully to Go.
2. **Counter R (`on_basic_damage`) puts ICD on failed 25% RNG roll (`wolf_actions.py:159-161`)**: `self.counter_ready_at = now + 250` is assigned before `if self.arena.rng.random() >= 0.25: return []`, so missed rolls still trigger the 250ms ICD. Ported faithfully to Go.
3. **Skill lifesteal & counter-R do not check buff presence (`wolf_actions.py:107, 156`)**: `_hit` computes the missing-HP skill vamp bonus without checking `has_buff(314104)`, and `on_basic_damage` does not check `has_buff(314103)` (only basic damage reduction `314101` in `tank_actions.py:1037` checks `has_buff(314101)` and is in `defense_buff`). Ported faithfully to Go.
4. **Dead/removed taunt key leak in `interrupt` (`wolf_actions.py:88-91`)**: If a taunted summon is removed from `arena.actors` before Wolf dies, `interrupt` iterates `list(self.taunts.items())` and skips `pop` when `target` is `None`. Harmless; Go's `ActorsInOrder()` exhibits equivalent behavior.

---

## Skill Description vs Python Discrepancies
1. **`[314101]` 嗜血狂热 (`SkillTemplate_table.xml`)**: XML `szDesc` describes the stale pre-rework passive ("basic and skill hits heal 25% of damage dealt and increase move speed by 15% for 1s"). Python (`wolf_actions.py` + `BuffTemplate 314112`) implements the reworked kit: basic hits heal 25% with no speed buff, while skill hits heal 25%–50% scaling with missing HP, deal 5% target current HP true damage (250ms ICD; Space bypasses ICD), and grant +50% move speed for 1.5s (`314112`), matching `[314401]`'s Vietnamese description.
2. **`[314201]` 饿狼突击 (`SkillTemplate_table.xml`)**: XML `szDesc2` states "瞬移到敌人位置" (teleport to enemy), whereas Python (`wolf_actions.py:321-347`) and native `iBulletEffectId=472` implement a 720 px/s dash over 360 range that stops on first enemy contact.
3. **`[314301]` Vuốt Giận Khiêu Khích (`BuffTemplate_table.xml` vs `SkillTemplate_table.xml`)**: `BuffTemplate` entries `314303`, `314304`, and `314305` have `iPersistTime=2500`, whereas `SkillTemplate [314301]` `szDesc` says 3 seconds and Python explicitly overrides duration to `3000ms` (`_buff(..., duration=3000)`).
4. **`[314401]` Lốc Xoáy Móng Vuốt (`SkillTemplate_table.xml`)**: XML `szDesc` states "Mọi sát thương gây ra hồi 25% thành HP" (all damage dealt heals 25%) alongside "HP càng thấp càng tăng hút máu kỹ năng (tối đa thêm 25%)". In Python (`wolf_actions.py:107, 250`), basic attacks heal a flat 25%, whereas skill hits (including E, Space, active R, and counter R, and all their true-damage components) heal `25% + 25% * (max_hp - hp) / max_hp` (up to 50%).
