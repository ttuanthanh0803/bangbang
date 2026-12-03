# Parity Review Report: Nezha (`tank_nezha`, ID `10000082`, `NezhaActions`)

## Scope
- Python oracle: `server/domain/actions/nezha_actions.py` (plus `server/domain/battle/tank_actions.py`, `melee_common.py`, `battle_levels.py`, `kakashi_borrowing.py`)
- Go target: `server-go/internal/domain/tanks/nezha.go`
- Go tests: `server-go/internal/domain/tanks/nezha_parity_test.go`
- XML references: `TankBaseTemplate_table.xml` (`10000082`), `SkillTemplate_table.xml` (`356100..356601`), `BuffTemplate_table.xml` (`356101..356502`)

---

## Function Parity Table

| Python (`NezhaActions`) | Go (`NezhaBehavior`) | Status | Notes |
|---|---|---|---|
| `SLOTS`, `FORM_BUFFS` | `nezhaSlots`, `nezhaFormBuffs` | `match` | Exact match |
| `__init__` | `NewNezhaBehavior`, `Init` | `match` | Registers `passiveReadyAt`; `ShiftDeadlines` missing for dynamic cast deadlines |
| `_skill(slot)` | `skill(slot)` | `match` | Exact slot->template mapping across base, `eFollow`, and `form.landed` |
| `_cooldown(slot, changed)` | `CooldownPacket`, `emitCD` | `diff` | `emitCD` suppressed `changed=true` (`S1579`) whenever `a.ActiveCaster == self` |
| `on_spawn(now)` | `OnSpawn` | `diff` | `cs.SkillID` only reset if `== 0`, not reset to `sk` on respawn |
| `attr_bonus(attributes, now)` | `AttrBonus` | `match` | Cancels XML `356325` attr `1` (`-0.1 * stacks`) |
| `combat_stat(key, now)` | `StatLoanDelta` | `match` | Adds `0.15 * form.power * form.count` for `iAttack` while `form.landed && HasBuff(356325)` (shared `actor.go` `GuildWeakenFactor` ordering noted below) |
| `damage(raw, now, ...)` | `DamageBonus` | `match` | `1 + 0.1 * stacks` when `356121` active |
| `on_damage(...)` | `OnDamage` | `match` | Applies `356121` on `Alive && HPLoss > 0` |
| `on_control(...)` | `OnControl` | `diff` | Missing `t.passiveReadyAt.Active` guard before `nowMS < AtMS` |
| `_protection(now)` | inline `applyBuffIDs(..., 356111, 356112)` | `match` | Exact match |
| `_vanished()` | `vanished()` | `match` | `t.form != nil && !t.form.landed` |
| `blocked(action, now)` | `Blocked` | `match` | `vanished || ready != nil || base` |
| `_speed(now)` | `SpeedOverride` | `match` | Returns `0, true` when `vanished` |
| `cc_immune(now, slow=...)` | `CCImmune` | `match` | Returns `vanished` |
| `IsUntargetable` / `DamageImmune` | `IsUntargetable` / `DamageImmune` | `diff` | Python clears `untargetable`/`damage_immune` before `nezha_land` damage loop while `_vanished()` stays true until after; Go used `vanished()` for both |
| `reject_buff(row, source, now)` | `RejectBuff` | `match` | `vanished && src.Camp != self.Camp` |
| `_max_hp_packet()` | `syncMaxHP` | `match` | `S1560` attr 3 with `ceil(MaxHP)` |
| `_end_form(now)` | `endForm` | `match` | Restores `MaxHP`, sets R CD, removes obj/buffs, clamps HP, emits CDs & `SyncSpeed` |
| `_end_follow(now)` | `endFollow` | `diff` | `emitCD(1, true)` dropped inside `Cast` follow-up due to `ActiveCaster == self` |
| `interrupt(now)` | `Interrupt` | `match` | Skips if `vanished && Alive`; cancels `ready` with `S1583`; cleans up form/follow on death |
| `_directions(start, dest, angles)` | `nezhaDirections` | `match` | `pycompat.Round` matches Python `round()` |
| `_root(target, now, chain)` / `nezha_spread` | `root` | `diff` | Spread loop filtered by `IsUntargetable` instead of `!IsAreaTargetable` |
| `_bullet_hit(flight, target, now)` | `bulletHit` | `diff` | **Critical**: `356601` passed `Critical: true` (2x damage) instead of `CriticalHandled: true` (`1.0 * AP` with `CriticalDisplay: true`) |
| `_return_ring(flight, pos, now)` | inline in `HandleFlight` | `match` | Spawns homing `356501` if alive & same generation |
| `_flight(flight, now)` | `HandleFlight` | `diff` | Missing `356100` in `piercingStep` filter; `356501` & `356201`/`356221` otherwise match |
| `_event(now, kind, data)` (`nezha_e`, `nezha_spread`, `nezha_form_start`, `nezha_land`, `nezha_form_end`, `nezha_follow_end`) | inline closures in `Cast` / `root` | `diff` | `nezha_land` target loop used `IsUntargetable` instead of `!IsAreaTargetable`; `intangible` cleared after damage loop instead of before |
| `cast(slot, start, dest, target_id, now)` | `Cast` | `diff` | `follow` dash called `SetMotion(..., dir=0, ...)` emitting duplicate `MoveEvent`; `RegisterDeadline` leaked per-cast pointers instead of `ShiftDeadlines` |
| — | `HandlesSlot0Cast`, `IsReady`, `ScaleFormMaxHP` | `extra-in-go` | Required Go `arena` interfaces |
| — | `ShiftDeadlines` | `missing-in-go` | Needed for dynamic `ready.end` / `form.end` / `eFollow.end` without leaking into `a.Deadlines` |

---

## Go-vs-Python Findings

### Critical / High
1. **[HIGH] `bulletHit` (`356601` transformed basic attack) deals 2x damage (`Critical` vs `CriticalHandled`)**:
   - Python (`nezha_actions.py:172-173`, `401-403`) shoots `356601` pellets with `raw = power` (`1.0 * iAttack`, representing `0.5 AP * 2`) and calls `self.damage(..., critical_handled=True, critical_display=True)`. In `tank_actions.py:1176-1191, 1311`, `critical_handled=True` suppresses crystal crit and leaves `crit = False` (no 2x multiplier in `damage_amount`), while `critical_display=True` displays the red crit popup (`S1605` `fury=1`).
   - Go (`nezha.go:315-321`) passed `Critical: proj.SkillTemplate == 356601` and omitted `CriticalHandled`, causing `actor.go:2583` to double the damage (`2.0 * AP` per pellet instead of `1.0 * AP`).

2. **[HIGH] `emitCD` drops `S1579` (`changed=true`) during `Cast`**:
   - Python (`nezha_actions.py:120, 426, 454`) emits `self._cooldown(1, True)` (`S1579` when `id == 1`, `S1572` when `id != 1`) inside `cast()` on both E entry (`356201 -> 356211`) and follow-up dash (`356211 -> 356201/356221`), in addition to `self._cooldown(1)` (`S1572`) at the end of `cast()`.
   - Go (`nezha.go:89-92`) had `if a.ActiveCaster == self { return }`, which dropped `t.emitCD(a, self, 1, true)` completely during `Cast`, preventing Flash slot-icon swaps (`S1579`), and would also drop `OnControl` non-current-slot updates if invoked during `Cast`.

### Medium
3. **[MEDIUM] `nezha_land` clears `untargetable`/`damage_immune` after the AoE damage loop instead of before**:
   - Python (`nezha_actions.py:345-361`) restores `self.info['untargetable']` and `self.info['damage_immune']` before dealing `2.1 * AP` landing damage, while keeping `cast['landed'] = True` after the loop (so `_vanished()` remains true for `cc_immune`/`reject_buff`/`interrupt`/`blocked`/`_speed`, while damage reflection / `OnDamage` counterattacks can hit Nezha during the landing hit).
   - Go (`nezha.go:178-203, 582-612`) tied `IsUntargetable` and `DamageImmune` directly to `vanished()`, keeping Nezha immune/untargetable throughout the landing damage loop.

4. **[MEDIUM] `nezha_land` and `nezha_spread` check `IsUntargetable` instead of `!IsAreaTargetable`**:
   - Python (`nezha_actions.py:312, 354`) uses `enemies(self, area=True)` -> `is_area_targetable()`, which hits burrowed/area-targetable actors (e.g. Stone God).
   - Go (`nezha.go:303, 591`) checked `IsUntargetable`, excluding such targets.

5. **[MEDIUM] `Cast` follow-up dash (`356211`) calls `SetMotion` with `dir=0`, emitting a duplicate `MoveEvent`**:
   - Python (`nezha_actions.py:407-413`) mutates `motion` silently and emits one `MoveEvent` (`Dest`, `720`, `kind=3`).
   - Go (`nezha.go:486-490`) passed `dir=0` to `SetMotion` (which in `actor.go:645` emits a `MoveEvent` with `startPt`) and then called `emitMoveScene` (a second `MoveEvent` with `Dest`). Passing `dir=8` suppresses the spurious `startPt` move event.

### Low
6. **[LOW] `HandleFlight` omits `356100` (base basic attack)**:
   - Python (`nezha_actions.py:243-244`) handles all Nezha projectiles except `356501`, `356201`, `356221` via `piercing_step(..., self._bullet_hit, pierce=False)`.
   - Go (`nezha.go:385`) excluded `356100`, falling through to `TankActor.FlightStep` (which uses launch-time `proj.AttackerAP` and `proj.SourceGeneration` rather than `piercingStep` / `bulletHit`).

7. **[LOW] Dynamic `RegisterDeadline` leak, missing `ShiftDeadlines`, `passiveReadyAt.Active` check, `OnSpawn` `SkillID` reset**:
   - `Cast` called `a.RegisterDeadline(&fl.end)` and `a.RegisterDeadline(&cast.end)` on every E/R cast, growing `a.Deadlines` unboundedly without `ShiftDeadlines`.
   - `OnControl` checked `nowMS < t.passiveReadyAt.AtMS` without `t.passiveReadyAt.Active`.
   - `OnSpawn` only initialized `cs.SkillID` if `== 0` rather than resetting to `nezhaSlots[s]`.

---

## Fixes Applied
- `server-go/internal/domain/tanks/nezha.go`:
  1. `bulletHit`: replaced `Critical: proj.SkillTemplate == 356601` with `CriticalHandled: proj.SkillTemplate == 356601` (keeping `CriticalDisplay: proj.SkillTemplate == 356601`).
  2. `emitCD`: changed `if a.ActiveCaster == self` to `if a.ActiveCaster == self && !changed && slot == a.CurrentSlot` so `S1579` (`changed=true`) and `OnControl` updates for other slots are emitted during `Cast`.
  3. Added `intangible bool` to `nezhaCast`, set `true` in `nezha_form_start`, cleared `false` before `tgts` damage loop in `nezha_land`; `IsUntargetable` and `DamageImmune` now check `t.form != nil && t.form.intangible`.
  4. Changed `other.IsUntargetable` / `tgt.IsUntargetable` to `!other.IsAreaTargetable` / `!tgt.IsAreaTargetable` in `root` (`nezha_spread`) and `nezha_land`.
  5. Changed `SetMotion` `dir` from `0` to `8` in `Cast` follow-up dash (`356211`).
  6. Added `proj.SkillTemplate != 356100` to `HandleFlight` so `356100` uses `piercingStep` -> `bulletHit` like Python.
  7. Removed dynamic `a.RegisterDeadline` calls on `fl.end` / `cast.end`, added `ShiftDeadlines(deltaMS int64)` for `t.ready.end`, `t.form.end`, `t.eFollow.end`, added `t.passiveReadyAt.Active` check in `OnControl`, and reset `cs.SkillID = sk` in `OnSpawn`.
- `server-go/internal/domain/tanks/nezha_parity_test.go`:
  - Added end-to-end parity tests covering `356601` 1x AP damage (no 2x overdamage) + red crit display, `S1579` E follow-up icon swap, single `MoveEvent` on `356211` dash, Universe Ring return catch (`1500ms * CDR`), multi-ring 80% decay (`0.2`), `356401` root + 1s spread + 5s immunity, `OnControl` passive heal + CD reduction + 3s cooldown, `nezha_land` reflection vulnerability vs `CCImmune`, `ShiftAll` across `eFollow` / `form` / `passiveReadyAt`, and death/respawn cleanup.

---

## Shared-File Issues (Deferred to Phase 3)
1. `server-go/internal/domain/arena/actor.go:1426-1463` (`CombatStat`): `StatLoanDelta` (`FlatPost`) is added before `GuildWeakenFactor` is applied, whereas Python `NezhaActions.combat_stat` adds `self.form['power'] * D('.15') * self.form['count']` after `super().combat_stat(key, now)` (after `weaken_factor`).
2. `server-go/internal/domain/arena/actor.go:3497` (`HandleInput` `MsgCBattleSkill`): `Start` truncates `pos.X` / `pos.Y` with `int(...)` instead of keeping float or rounding.
3. `server-go/internal/domain/tanks/kit_helpers.go:52` (`emitMoveScene`): sets `Direction: 0` instead of `8` (Python `_move_event` uses `8`).

---

## Known Python Bugs (ADR-0005)
1. **Return ring `356501` unconditionally overwrites E cooldown to `now + skill_cooldown(1500, 1)`**: even if E's remaining cooldown (e.g. via `on_control` reductions) was already `< 1500ms`, catching the return ring increases it back to `now + skill_cooldown(1500, 1)`. Ported faithfully.
2. **`on_damage` triggers `356121` on ANY `hit.hp_loss > 0`**, not only skill damage as `356401` XML states. Ported faithfully.
3. **`nezha_land` sets `cast['landed'] = True`, `self.max_hp`, and `commit_hp(min(self.max_hp, self.hp + bonus))` unconditionally after the damage loop**, even if reflected damage killed Nezha during the loop. Ported faithfully.

---

## Skill Description vs Python Discrepancies
1. **`[356401]` passive damage & CC reduction**: `356401` XML `szDesc` says `"受到的技能伤害和控制效果降低100%，持续1.5秒"`, whereas `BuffTemplate` `356111`/`356112` XML (`fEffectValA=-0.5`), `356301` XML (`giảm 50%`), and Python (`tank_actions.py:617, 1093`) all reduce skill damage and CC duration by **50%** (and `356112` buff description says `30%` while `fEffectValA=-0.5`).
2. **`[356401]` vs `[356101]` on-hit passive**: `356401` XML says `"受到技能伤害时，移动速度和攻击速度都会提高10%"` (skill damage only; move speed + attack speed), whereas `[356101]` XML and Python (`on_damage` + `356121` + `NezhaActions.damage`) trigger on **any** `hp_loss > 0` and grant **+10% move speed and +10% damage dealt** (no attack speed bonus).
3. **`[356401]` control CD reduction**: `356401` XML says `"降低所有技能冷却10%"`, whereas Python `on_control` subtracts flat `800ms` (slot 1), `800ms` (slot 10), and `3000ms` (slot 2) — 10% of base cooldown rather than remaining cooldown.
4. **`[356301]` Space form stats (`356324`/`356325`)**: `BuffTemplate` `356324`/`356325` XML says `+20%` base + `+10%` per stack up to `50%`, whereas `356301` XML and Python grant **+15% MaxHP & physical AP per enemy tank hit (capped at 3 stacks = +45%)**, and Python explicitly subtracts `356325` `attr 1` so `iEgAtk` is not increased. Also `FORM_BUFFS` duration in Python is `12000ms` (`1000ms` vanish + `12000ms` landed = `13000ms`), while XML `iPersistTime=13000`, and `_protection` (`356111`/`356112`) is applied on E, E-follow, Space, and R casts (not only Space/passive).
5. **`[356201]` `szDesc2` return-ring CD**: `szDesc2` mentions reducing both Universe Ring and Wind Fire Wheels cooldowns; `356211` has no independent cooldown once cast, and catching `356501` sets slot 1 cooldown to `1500ms * CDR`.
