# Parity Review Report: `scorpion` (`10000069`, `ScorpionActions`)

- **Python oracle**: `server/domain/actions/scorpion_actions.py`
- **Go target**: `server-go/internal/domain/tanks/scorpion.go`
- **Go test**: `server-go/internal/domain/tanks/scorpion_parity_test.go`
- **XML references**: `TankBaseTemplate_table.xml` (`10000069`), `SkillTemplate_table.xml` (`343100`, `343101`, `343201`, `343211`, `343301`, `343401`), `BuffTemplate_table.xml` (`343101`, `343102`, `343111..343120`, `343201..343203`, `343302`, `343304`, `343305`, `343321`, `343322`), `EffectTemplate_table.xml` (`343100..343401`).

---

## Function Parity Table

| Python (`ScorpionActions`) | Go (`ScorpionBehavior`) | Status | Notes |
|---|---|---|---|
| `SLOTS`, `POISON`, `DOT`, `__init__` | `scorpionSlots`, `scorpionPoison`, `scorpionDOT`, `newScorpionBehavior` | `match` | `spaceCount=2`, `spaceNextCharge` cleared, `marks` map, `spray=nil`. |
| — | `HandlesSlot0Cast`, `syncSpaceCharge` | `extra-in-go` | Required Go hooks to route slot 0 through `Cast` and sync `Cooldowns[0,1,2,10]` + Space `Charges`. |
| `_cooldown(slot, changed=False)`, `_basic_slot()` | `CooldownPacket`, `emitCD`, `emitBasicSlot` | `diff` | `emitCD` checked `if a.ActiveCaster == self { return }`, which suppressed: (1) `S1572` on Space charge refill in `Arena.Step` -> `Update` (`a.ActiveCaster == actor, a.CurrentSlot == -1`), and (2) `S1579` + `S1572` for slot 0 inside `Cast(slot=1)` (`a.ActiveCaster == self, a.CurrentSlot == 1`). |
| `on_spawn(now)` | `OnSpawn` | `match` | Registers `spaceNextCharge`, syncs Space charges/slots, applies `343101` + `343102`, emits basic slot `1579`/`1572`. |
| `remove_buff(template, now, *, expired=False)` | `RemoveBuff` | `match` | Emits basic slot `1579`/`1572` when `343201` is removed or expires. |
| `update(now)` | `Update` | `match` | Refills Space charges at `SkillCooldown(15000, -1)` up to 2, clears `spaceNextCharge` at 2, emits slot 2 `S1572` (previously dropped by `emitCD` bug above). |
| `interrupt(now)` | `Interrupt` | `match` | Clears `s.spray = nil` without emitting `S1583`. |
| `on_target_death(target, now)` | `OnTargetDeath` | `match` | Deletes `victim.ID` from `s.marks`. |
| `_mark_valid(target, mark, now, *, final_tick=False)` | `markValid` | `match` | Verifies pointer identity, `Alive`, `targetGen`, `BuffVersion`, `nowMS <= end` (`finalTick`) or `nowMS < end && HasBuff`. |
| `_poison(target, power, generation, now)` | `applyPoison` | `diff` | Go called `removeBuffIDs(a, target, nowMS, scorpionPoison...)` unconditionally on all 10 templates even when absent (triggering 9–10 extra `BuffVersions++` and `SyncSpeed` calls), whereas Python checks `if target.has_buff(template, now)` first. |
| `_consume(target, now)` | inlined in `Cast(slot=2)` | `match` | Deletes `s.marks[ac.ID]`, removes `mark.template` if `HasBuff` and `BuffSource == self.ID`. |
| `_event('scorpion_dot')` | `dotTick` | `match` | Checks `markValid(..., finalTick=true)`, 50% lifesteal only when `owner.Alive && owner.Generation == mark.srcGen`, `Periodic: true`, `DOT[stacks-1] * power`, reschedules `now+1000` if `now < end` else pops mark (no natural-expiry explosion). |
| `_flight(flight, now)` | `HandleFlight` | `diff` | 1) `a.CheckAbsorbed` was checked inside `for _, c := range contacts` (missed when `contacts` was empty, e.g., Aquaman 85px off-line). 2) Used manual bubble sort instead of `sort.SliceStable` and did not update `proj.Pos = end`. |
| `_event('scorpion_spray')` | `stepSpray` | `match` | Checks `s.spray == cast && self.Alive && self.Generation == cast.generation`, emits `343401` scene skill, cone `dist <= 480 && (dist == 0 || dot >= dist*cos(15°))`, `0.58 * power` energy dmg + 1 poison stack, 5 ticks (`idx 0..4`) every 300ms. |
| `_explode(...)` | inlined in `Cast(slot=2)` | `match` | `raw = power * (1 + 0.5 * ((stacks-1)/3))` (`1.0, 1.5, 2.0, 2.5`), `dist <= 120` (no `IsUntargetable` filter), 25% lifesteal, applies `343321` + `343322` at 10 stacks. |
| `cast(slot, start, dest, target_id, now)` | `Cast` | `match` | Guards (`SLOTS`, `blocked('attack')`, `skill_sealed`, `cooldowns[slot] > now`, `space_count`, `inside`/`start == dest`), cooldowns (`FireIntervalMS`, `6000`, `5000`, `8000`), E buffs `343201..343203` + basic slot emit, R spray init, Space charge consume + pre-damage mark snapshot/consume + `343301`/`343303` object (`300ms`) + `2.37*power` AoE (`50%` lifesteal) + `343302/343304/343305` + `_explode`. |

---

## Go-vs-Python Findings

### High Severity
1. **`emitCD` suppresses `S1572`/`S1579` when `a.ActiveCaster == self`** (`scorpion.go:85-88`):
   - `Arena.Step` (`arena.go:926-927`) sets `a.ActiveCaster = actor` and `a.CurrentSlot = -1` during `Update`, and `executeCast` (`actor.go:3510-3511`) sets `a.ActiveCaster = t` and `a.CurrentSlot = req.Slot` during `Cast`.
   - Because `emitCD` returned early whenever `a.ActiveCaster == self`, Go silently dropped:
     - `S1572` for slot 2 when Space recharged in `Update`, and
     - `S1579` + `S1572` for slot 0 (`343211`) when E (`slot=1`) was cast in `Cast`.
2. **`HandleFlight` checks `a.CheckAbsorbed` only after finding target `contacts`** (`scorpion.go:297`):
   - In Python (`battle_runtime.py:574`), `_aquaman_absorbs` runs before `_flight`. Checking `a.CheckAbsorbed` inside `for _, c := range contacts` fails when Aquaman's 96px absorb aura intercepts `343100`/`343211` without a direct contact in `contacts` (e.g., 80px off-path vs 36px/60px bullet contact radius).

### Low Severity
3. **`applyPoison` calls `RemoveBuffByTemplate` on absent poison templates** (`scorpion.go:190`):
   - `removeBuffIDs(a, target, nowMS, scorpionPoison...)` invokes `RemoveBuffByTemplate` on all 10 IDs (`343111..343120`) instead of guarding `if target.HasBuff(tmpl, nowMS)` like Python (`scorpion_actions.py:85-87`), causing spurious `BuffVersions` increments and `SyncSpeed` calls.
4. **`HandleFlight` uses manual bubble sort and skips `proj.Pos = end`** (`scorpion.go:277-283`):
   - Replaced with `sort.SliceStable` and updated `proj.Pos = end` for consistency with `FlightStep`.

---

## Fixes Applied

Applied in `server-go/internal/domain/tanks/scorpion.go` and verified with `server-go/internal/domain/tanks/scorpion_parity_test.go`:
1. Updated `emitCD` guard from `if a.ActiveCaster == self` to `if a.ActiveCaster == self && !changed && slot == a.CurrentSlot` so `Update` (`CurrentSlot == -1`) emits slot 2 `S1572` on recharge and `Cast(slot=1)` (`CurrentSlot == 1`) emits slot 0 `S1579` + `S1572` for `343211`, while `executeCast` still emits the cast slot's `CooldownPacket` once.
2. Moved `a.CheckAbsorbed(self, proj, start, end, prevMS, nowMS)` before `WallContact` / `contacts` in `HandleFlight`, switched contact sorting to `sort.SliceStable`, and updated `proj.Pos = end`.
3. Guarded poison removal in `applyPoison` with `if target.HasBuff(tmpl, nowMS)` matching Python.
4. Added comprehensive lifecycle parity tests in `scorpion_parity_test.go` covering:
   - E (`343201`) basic-slot `S1579`/`S1572` switch & expiry revert, `343211` wall-pierce + multi-target pierce + radius 60, and `CheckAbsorbed` pre-contact.
   - Poison 10-stack DOT scaling (`0.10..0.75`), 50% lifesteal (suppressed when owner dead/respawned), 1s clock retention on refresh, 30% wound, 20% damage reduction toward poison owner, cleanse invalidation, natural expiry without explosion, and `OnTargetDeath`.
   - Space (`343301`) pre-damage mark consumption, `2.37*power` AoE (`50%` lifesteal) + `343304` 25% damage reduction, `120px` explosion scaling (`1.0/1.5/2.0/2.5`), 10-stack `343321`+`343322` root/basic-seal, `343303` object 300ms expiry, 2-charge `S1572` recharge emission in `Update`, and `ShiftAll`.
   - R (`343401`) 5-tick cone spray (`480px`, ±15°, `0.58*power` + poison), stun/death `Interrupt`, and `ShiftAll`.

---

## Shared-File Issues (Deferred to Phase 3)

1. `server-go/internal/domain/bots/profiles_ai01_20.go:314-345, 2018-2020`:
   - `AIObserveContact` has no `case 10000069:` branch to populate `sample.Marks` from `s.marks` (`bot_ai03.py:29-33`), so AI03 Scorpion bots always observe `Marks == 0`.
   - `choices` (`case 10000069`) does not check `!s.spray` before queuing R (`slot=10`), whereas `bot_ai03.py:145` checks `and not actor.spray`.
2. `server-go/internal/domain/arena/actor.go:3540-3550` vs `server/domain/battle/tank_actions.py:1902-1914`:
   - In Python `handle()`, `pk_safe_until = 0`, `break_stealth`, and `remove_buff(358902)` happen before `cast_packets`; in Go `executeCast`, they run after `t.Behavior.Cast(...)` returns.

---

## Known Python Bugs (ADR-0005)

1. **`_flight` and `scorpion_dot` omit `source_generation=` in `self.damage(...)`** (`scorpion_actions.py:144, 190`):
   - If Scorpion dies and respawns while a projectile is in flight or a poison DOT is still ticking, `damage()` attributes kill credit/crystal vamp using the new `self.generation` instead of `flight['source_generation']` / `mark['source_generation']` (though `scorpion_dot` explicitly checks `self.generation == mark['source_generation'] and self.alive` for its 50% `steal`). Ported faithfully in Go.
2. **`scorpion_spray` does not re-check `self.alive` mid-tick** (`scorpion_actions.py:211-225`):
   - If a target's reflect/thorns kills Scorpion mid-spray, `interrupt()` sets `self.spray = None` (stopping future ticks), while remaining targets in the current tick still take damage. Ported faithfully in Go.

---

## Skill Description vs Python Discrepancies

1. **`Skill [343101]` Passive vs `Skill [343401]` Passive & `scorpion_actions.py`**:
   - `[343101]` XML description states poison deals **5% energy attack per second**, **explodes upon expiration** for 100% (+25% per 3 stacks) with **25% lifesteal**, and at 10 stacks **slows move speed & defense by 50% for 1.5s**.
   - Python (`scorpion_actions.py`) and `[343401]` XML / `EffectTemplate [343121..343130]` instead use the **10%..75% DOT table** (`DOT = (.10, .13, .16, .20, .24, .31, .38, .48, .60, .75)`) with **50% lifesteal**, **do not explode on natural expiration** (`# No natural-expiry explosion.`), and only explode via Space (`343301`) with a 2s root + basic-attack seal (`343321`, `343322`) at 10 stacks.
2. **`Skill [343201]` / `[343211]` Building Damage Reduction**:
   - `[343201]` XML text (`技能持续期间普通攻击对建筑造成的伤害降低75%`) and `EffectTemplate [343211]` (`nBuildingAmend=25`) specify a 75% damage reduction against buildings, which is not implemented in Python `scorpion_actions.py` or `tank_actions.py`.
3. **`Skill [343301]` Space Lifesteal, Poison Application, and Explosion Scaling**:
   - Python grants **50% lifesteal** on Space's `2.37 * power` AoE hit and **25% lifesteal** on `_explode`, whereas `[343301]` XML does not mention Space lifesteal (`[343101]` mentions 25% on explosion).
   - `[343301]` XML says Space inflicts poison (`造成毒素入侵`), whereas Python consumes existing marks without applying poison stacks on Space.
   - `EffectTemplate [343311..343320]` lists geometric scaling (`1, 1.5, 2.25, 3.375`), while Python retains linear scaling `1 + 0.5 * ((stacks - 1) // 3)` (`1.0, 1.5, 2.0, 2.5`) matching `[343301]` XML text.
4. **`Skill [343401]` Passive Trigger Scope**:
   - `[343401]` XML text says all basic attacks and skills apply 1 stack of poison, whereas Python applies poison only on basic attacks (`343100`, `343211`) and R (`343401`), not Space (`343301`).
