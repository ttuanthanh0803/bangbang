# QuanVu (`10000056`, `QuanVuActions`) 3-Way Parity Review

- **Python oracle**: `server/domain/actions/quanvu_actions.py`, `server/domain/battle/quanvu_hint.py`
- **Go implementation**: `server-go/internal/domain/tanks/quanvu.go`
- **Go tests**: `server-go/internal/domain/tanks/quanvu_parity_test.go`
- **XML references**: `TankBaseTemplate_table.xml` (`10000056`), `SkillTemplate_table.xml` (`331100`, `331101`, `331201`, `331203`, `331211`, `331221`, `331301`), `BuffTemplate_table.xml` (`331102`, `331202`, `331204`, `331205`, `331206`, `331211`, `331212`, `331222`, `331224`, `331304`, `359301`), `EffectTemplate_table.xml` (`331201`, `331203`, `331221`, `331301`, `331302`, `331303`)

---

## 1. Function Parity Table

| Python Symbol | Go Symbol | Status | Notes |
|---|---|---|---|
| `QuanVuActions.__init__` | `newQuanVuBehavior`, `OnSpawn` | `match` | Loads same 5 skills, 10 buffs, 5 effects, `dashEffect` (331201); initializes `rMax`/`rCount`, registers deadlines (`eSecondUntil`, `rNextCharge`), syncs R charge slot. |
| `QuanVuActions.damage_bonus` | `QuanVuBehavior.DamageBonus` | `diff` | Logic matches (`target.hp * 2 < target.max_hp` -> `1 + 0.25`); Go fallback when `cat == nil` was `"0"` instead of `"0.25"`. |
| `QuanVuActions.projectile_targetable` | `QuanVuBehavior.ProjectileTargetable` | `diff` | `isQuanVuTankTarget` checked `IsNPC`, `IsRobo`, `IsMapObject`, `IsSummon` but omitted `v.NPCTemplateID == 0` (Python checks `not target.info.get('npc_template')`). |
| `QuanVuActions.on_death` | `QuanVuBehavior.OnDeath` | `match` | Clears `eSecondUntil` and increments `dashID` / `self.DashID`. |
| `QuanVuActions.on_dash_hit` | `QuanVuBehavior.OnDashHit` | `match` | Stops dash through water/obstacles at rounded `proj.Pos`, sets `ForcedUntil`, emits `331203` skill event, applies `331204` root to target and AoE enemy targets within `168`px after `200%` physical damage. |
| `QuanVuActions._cooldown` | `QuanVuBehavior.CooldownPacket`, `emitCD` | `match` | Encodes `{0:331100, 1:331201, 2:331301, 10:331221}` with E2 override `331211`/`end=0` and R charge count/nextCharge; emits `S1579` when `changed && id == 1`, else `S1572`. |
| `QuanVuActions._knockback_space_target` | `QuanVuBehavior.knockbackSpaceTarget` | `diff` | Go called `target.StopPosition(...)` (mutating `Position`/`Motion`) instead of pure-query `target.PeekStopPosition(...)` before the `distance == 0` guard and `Interrupt`; also had wrong `cat == nil` fallbacks (`200`/`720` vs `72`/`480`). |
| `QuanVuActions._space_hit` | `QuanVuBehavior.spaceHit` | `diff` | Logic matches; Go `cat == nil` fallbacks had `"0.25"` (instead of `"0.3"`) for `331301` execute threshold and `"1"` (instead of `"3.6"`) for `331302` primary damage. |
| `QuanVuActions.update` | `QuanVuBehavior.Update` | `diff` | Logic matches; Go `cat == nil` fallback for `331221.iCoolTime` was `8000` instead of `6000`. |
| `QuanVuActions.cast` | `QuanVuBehavior.Cast`, `HandlesSlot0Cast` | `diff` | Slot 10 (R) computed `rawR` outside the AoE victim loop (Python computes `combat_stat('iAttack') * fAddVal` inside the loop); multiple `cat == nil` fallbacks did not match XML (`iRange`, `fEffectVal`, `iPersistTime`, `iCoolTime`, `fAddVal`). |
| — | `QuanVuBehavior.syncRCharge` | `extra-in-go` | Syncs R `Charges` and `NextCharge` onto `self.Cooldowns[10]` for `SkillCooldown` / `ShiftDeadlines`. |
| `quanvu_hint.survives_execute` | — | `missing-in-go` | In `server/domain/battle/quanvu_hint.py`; execute hint system not yet ported to Go `arena/`. |
| `quanvu_hint.ready` | — | `missing-in-go` | In `server/domain/battle/quanvu_hint.py`; execute hint system not yet ported to Go `arena/`. |
| `quanvu_hint.eligible_target` | — | `missing-in-go` | In `server/domain/battle/quanvu_hint.py`; execute hint system not yet ported to Go `arena/`. |
| `quanvu_hint.eligible` | — | `missing-in-go` | In `server/domain/battle/quanvu_hint.py`; execute hint system not yet ported to Go `arena/`. |
| `quanvu_hint.sync` | — | `missing-in-go` | Called from `battle_runtime.py` (`tick`, `handle`, `handle_for`); Go `arena/` lacks runtime execute-hint S1558/S1559 sync. |

---

## 2. Go-vs-Python Findings (by Severity)

### Medium
1. **`knockbackSpaceTarget` mutates `target.Position`/`target.Motion` before `distance == 0` guard and `Interrupt`** (`quanvu.go:231`):
   - Python `_knockback_space_target` (`quanvu_actions.py:123`) calls `origin = target.stop_position(now)`, which is a **pure query** in `tank_actions.py:135`. It only writes `target.position, target.motion = origin, None` when `distance > 0` and `origin != current`.
   - Go called `target.StopPosition(a, nowMS, false)`, which unconditionally overwrites `target.Position` and sets `target.Motion = nil` even when `distance == 0` (no knockback happens) or when `origin == cur` right before `Interrupt`.
   - **Fix**: Replace `target.StopPosition(a, nowMS, false)` with `target.PeekStopPosition(a, nowMS)`.

2. **Slot 10 (R) AoE loop evaluates `CombatStat("iAttack")` outside the target loop** (`quanvu.go:460`):
   - Python (`quanvu_actions.py:369`) evaluates `self.combat_stat('iAttack', now) * D(self.effects[331221]['fAddVal'])` inside the `for victim` loop, so if hitting an earlier target triggers an `OnDamage`/`OnSkillDamage` debuff or stat change on QuanVu, subsequent victims use the updated AD.
   - Go evaluated `rawR` once before the loop.
   - **Fix**: Compute `rawR` inside the `for _, v := range a.ActorsInOrder()` loop using `rMult := rowDec(q.effects[331221], "fAddVal", "1.5")`.

3. **`isQuanVuTankTarget` omits `NPCTemplateID == 0` check** (`quanvu.go:222-224`):
   - Python checks `not target.info.get('npc_template') and not target.info.get('map_object')` in `projectile_targetable`, `_space_hit`, and R (`slot == 10`).
   - Go checked `(!v.IsNPC || v.IsRobo) && !v.IsMapObject && !v.IsSummon`. An actor with `NPCTemplateID != 0` whose `IsNPC`/`IsSummon` flag was not set would wrongly be treated as a tank target.
   - **Fix**: Add `&& v.NPCTemplateID == 0` to `isQuanVuTankTarget`.

### Low
4. **Incorrect `cat == nil` XML fallback constants across `quanvu.go`**:
   - `q.buffs[331102]["fEffectValA"]`: `"0"` -> `"0.25"`
   - `q.skills[331221]["iCoolTime"]`: `8000` -> `6000`
   - `q.effects[331303]["nEffectValB"]`: `200` -> `72`
   - `q.effects[331303]["fEffectVal"]`: `720` -> `480`
   - `q.effects[331301]["fEffectVal"]`: `"0.25"` -> `"0.3"`
   - `q.effects[331302]["fAddVal"]`: `"1"` -> `"3.6"` (line 299)
   - `q.skills[331211]["iRange"]`: `400` -> `216`
   - `q.skills[331301]["iRange"]`: `400` -> `288`
   - `q.buffs[331212]["iCoolTime"]`: `500` -> `300`
   - `q.buffs[331212]["iPersistTime"]`: `2000` -> `900`
   - `q.skills[331201]["iRange"]`: `400` -> `480`
   - `q.dashEffect["fEffectVal"]`: `720` -> `960`
   - `q.buffs[331205]["iPersistTime"]`: `4000` -> `3000`
   - `q.effects[331203]["fAddVal"]`: `"1"` -> `"2.0"`
   - `q.effects[331221]["fAddVal"]`: `"1"` -> `"1.5"`

---

## 3. Fixes Applied

- Updated `server-go/internal/domain/tanks/quanvu.go`:
  1. Switched `target.StopPosition(a, nowMS, false)` to `target.PeekStopPosition(a, nowMS)` in `knockbackSpaceTarget`.
  2. Moved `rawR` calculation inside the R (`slot == 10`) victim loop in `Cast`.
  3. Added `v.NPCTemplateID == 0` to `isQuanVuTankTarget`.
  4. Aligned all `cat == nil` fallback values with the XML tables.
- Added regression tests in `server-go/internal/domain/tanks/quanvu_parity_test.go`:
  - `TestQuanVuSpaceKnockbackZeroDistPreservesMotion` (verifies `PeekStopPosition` does not wipe `victim.Motion` when `distance == 0`)
  - `TestQuanVuRReevaluatesAttackInsideAoELoop` (verifies `CombatStat("iAttack")` is re-evaluated per victim during R AoE)
  - `TestQuanVuNPCTemplateIDExcludedWithoutIsNPC` (verifies `NPCTemplateID != 0` is excluded from E1 dash stop, R E-CD reduction, and Space execute)
  - `TestQuanVuShiftAllAndRespawnLifecycle` (verifies `ShiftAll` shifts `eSecondUntil`, `rNextCharge`, E2 DoT ticks, and `OnDeath`/`Respawn` clears `eSecondUntil` and `dashID` without wiping E1/R cooldowns)

---

## 4. Shared-File Issues (Deferred to Phase 3)

1. **`quanvu_hint.py` not implemented in Go (`arena/` / `app/battle/`)**:
   - Python `server/domain/battle/quanvu_hint.py` (`sync`, `ready`, `eligible_target`, `survives_execute`) is invoked by `battle_runtime.py` (`tick`, `handle`, `handle_for`) and `battle_persistence.py` when `room['quanvu_execute_hint']` is `True`. It emits private `S1558`/`S1559` buff indicator packets (`TEMPLATE = 990056`, `INSTANCE_BASE = 0x7E000000`) on eligible enemy tanks (`<= 30% HP`, in 288px Space range, not rescued).
   - Go already parses `QuanVuExecuteHint` in `server-go/internal/domain/bots/setup.go` and loads `quanvu_hint_client.json` in `server-go/internal/gamedata/catalog.go`, but `arena.Arena` has no `QuanVuExecuteHint` option or `Step`/`HandleInput` hook calling hint sync.
2. **Extra `S1572` packet on E1 cast (`server-go/internal/domain/arena/actor.go:3543-3545`)**:
   - `TankActor.executeCast` unconditionally emits `t.Behavior.CooldownPacket(...)` (`S1572`) whenever `Cast` returns `true` and emitted packets/scene updates. On QuanVu E1 (`id == 1`), `Cast` already emitted `S1579` via `emitCD(a, self, 1, true)`, so Go emits both `S1579` and `S1572` whereas Python `quanvu_actions.py` emits only `S1579` on E1 cast for `id == 1`.

---

## 5. Known Python Bugs (ADR-0005)

- None beyond intentional design choices documented in Python comments (`R_USE_INTERVAL_MS = 1500` over XML `2000`; Space execute CD `1500` ms over `331221` Chinese desc `2s`; `is_tank` allowing `Robo` while excluding `npc_template`/`map_object`). Ported faithfully to Go.

---

## 6. Skill Description vs Python Discrepancies

1. **Space cooldown after execute (`331221` vs `331301` vs Python)**:
   - `SkillTemplate 331221` Chinese `szDesc` states Space cooldown is reduced to `2秒` (`2000` ms), whereas `331301` `szDesc2` states `còn 1,5 giây hồi Space` (`1500` ms). Python (`quanvu_actions.py:186`) and Go use `1500` ms.
2. **Space passive reset trigger (`331221` Chinese `szDesc` vs `331101`/`331301` vs Python)**:
   - `331221` Chinese `szDesc` says "after killing an enemy with Space" (implying any Space kill), whereas `331101` and `331301` `szDesc2` specify "only when Space execute succeeds". Python (`quanvu_actions.py:166-194`) and Go only trigger passive heal/CD resets on execute kills, not raw 360% Space kills.
3. **R use interval (`iStackCoolTime=2000` vs `szDesc` `1.5秒` vs Python)**:
   - `SkillTemplate 331221` attribute `iStackCoolTime` is `2000`, while `szDesc` says `1.5秒`. Python (`R_USE_INTERVAL_MS = 1500`) and Go use `1500` ms.
4. **R E-cooldown reduction (`331221` Chinese `szDesc` `10%` vs Vietnamese `1s/tank`)**:
   - `331221` Chinese `szDesc` says hitting an enemy reduces E cooldown by `10%`, whereas the Vietnamese line in `szDesc`/`szDesc2` says `Mỗi Tank địch trúng chiêu giảm 1 giây hồi chiêu E` (`1000` ms per enemy tank hit). Python (`quanvu_actions.py:382`) and Go implement `1000 * tank_hits` ms.
5. **Space execute `< 30%` vs `<= 30%` and "players only" (`331301`)**:
   - `331301` Chinese `szDesc` says `< 30%` and "players only" (`斩杀对象只能是玩家`), whereas `szDesc2` says `tối đa 30% HP` (`<= 30%`). Python (`quanvu_actions.py:155-156`) and Go use `<= 0.3 * max_hp` and allow executing `Robo` (`not npc_template and not map_object`).
6. **E1 unstoppable duration (`331201` `szDesc` vs `Buff 331206`)**:
   - Both `331201` `szDesc` and `Buff 331206` specify `2秒` (`2000` ms), matching Python and Go.
7. **E2 damage (`331201`/`331211` `szDesc` vs `Buff 331212`)**:
   - `szDesc` describes E2 as dealing 200% physical damage and 1s knockup; Python and Go implement this via `Buff 331211` (1s knockup) + `Buff 331212` (`50%` immediate + `3 x 50%` DoT ticks at 300/600/900ms = 200% total if not cleansed/killed early).
