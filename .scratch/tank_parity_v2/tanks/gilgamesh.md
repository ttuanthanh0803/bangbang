# Tank Parity Review: Gilgamesh (`tank_gilgamesh`, `10000088`)

- **Python Oracle**: `server/domain/actions/gilgamesh_actions.py` (`GilgameshActions`)
- **Go Implementation**: `server-go/internal/domain/tanks/gilgamesh.go` (`GilgameshBehavior`)
- **Go Tests**: `server-go/internal/domain/tanks/gilgamesh_parity_test.go`
- **XML Reference**: `TankBaseTemplate_table.xml` (`10000088`), `SkillTemplate_table.xml` (`362100`, `362101`, `362201`, `362301`, `362401`, `362501`), `BuffTemplate_table.xml` (`362101`-`362404`), `EffectTemplate_table.xml` (`362100`-`362501`)

---

## Function Parity Table

| Python (`GilgameshActions`) | Go (`GilgameshBehavior`) | Status | Notes |
|---|---|---|---|
| `SLOTS`, `SPACE_BUFFS`, `__init__` | `gilgameshSlots`, `gilgameshSpaceBuffs`, `NewGilgameshBehavior` | `diff` | `gilMark.hits` used `[]int64` instead of `[]arena.Deadline`; missing `ShiftDeadlines`. |
| `_cooldown(self, slot)` | `CooldownPacket`, `emitCD`, `syncCooldownSlots` | `diff` | `syncCooldownSlots` ranged over `map` `gilgameshSlots`; switch to ordered slice `[0, 1, 2, 10]`. `CooldownPacket` matches `<IBbQQI` (`1572`). |
| *(slot 0 fallback guard)* | `HandlesSlot0Cast` | `match` | Prevents `TankActor.executeCast` physical fallback on rejected slot 0. |
| `on_spawn(self, now)` | `OnSpawn` | `match` | Clears `marks`, applies `362101` and `362102` (permanent). |
| `cc_immune(self, now, *, slow=False)` | `CCImmune` | `match` | `t.sweep != nil && nowMS < t.sweep.begin.AtMS` blocks both hard CC and slows during 300ms windup. |
| `_end_sweep(self, now)` | `endSweep` | `match` | Clears `sweep` and removes active `SPACE_BUFFS` (`362302`-`362305`). |
| `interrupt(self, now)` | `Interrupt` | `match` | Ends sweep if `!self.Alive` or `nowMS >= sweep.begin`. |
| `update(self, now)` | `Update` | `match` | Ends sweep if `sweep != nil && nowMS >= sweep.begin && SkillSealed(2)`. |
| `on_target_death(self, target, now)` | `OnTargetDeath` | `match` | Deletes target from `marks`. |
| `_hit(self, target, raw, generation, now, *, periodic=False)` | `hit` | `diff` | `hits` stored `[]int64` without `ShiftDeadlines`; otherwise energy damage, HP-loss/alive/generation checks, 2000ms window, 7-hit `362107` (2000ms) + `362403` object (500ms) match Python. |
| `_flight(self, flight, now)` | `HandleFlight` | `match` | Intercepts `362501` via `piercingStep(..., pierce=False, 36.0)` calling `hit`; `362100` uses default `FlightStep`. |
| `_event` (`gil_field`) | `stepField` | `diff` | Missing `!tgt.IsAreaTargetable(ar, dueMS)` filter (and pre-loop `enemies(..., area=True)` snapshot), causing E field to hit stealthed (`358902`) enemies. |
| `_event` (`gil_weapon`) | `stepWeapon` | `match` | Fires 40 `362501` shots (`idx=0..39`, 100ms apart from `now+400` to `now+4300`), RNG `offset = -48 + 96*Float64()`, `ThroughWalls: true`, `0.72 * iEgAtk`, ends sweep on `idx == 39` or seal. |
| `_event` (`gil_sweep_end`) | *(none)* | `missing-in-go` | Dead branch in Python (never queued anywhere). |
| `cast(self, slot, start, dest, target_id, now)` | `Cast` | `match` | Guards, CDs (`fire_interval`, `8000`, `25000`, `8000`), and effects for slots `0`, `1`, `2`, `10` match Python. |
| *(none)* | `ShiftDeadlines` | `missing-in-go` | Needed to shift `gilMark.hits` deadlines during `Arena.ShiftAll(deltaMS)`. |

---

## Go-vs-Python Findings

### High
1. **E field (`stepField`) hits stealthed / area-untargetable enemies (`gilgamesh.go:177-183`)**:
   - Python (`gilgamesh_actions.py:101`) uses `enemies(self, area=True)` (`melee_common.py:79-86`), which snapshots `a.alive and a.camp != actor.camp and a.is_area_targetable()` before looping.
   - Go `stepField` omitted `!tgt.IsAreaTargetable(ar, dueMS)`, causing Gilgamesh E to damage and apply `362203` to `358902`-stealthed enemies without true sight. (`gilgamesh_parity_test.go:90-102` also had the inverted assertion). Verified directly against Python `BattleArena`: stealthed `p2` takes 0 damage and does not receive `362203`.
2. **`gilMark.hits` timestamps unshifted on `Arena.ShiftAll` (`gilgamesh.go:27-31, 132-158`)**:
   - Python stores `dict(begin=now)` in `mark['hits']`, which `battle_persistence.py:218-238` shifts on pause/resume (`'begin' in TIMES`).
   - Go stored `hits []int64` (bypassing `ValidateNoUnregisteredTimeFields`'s suffix check) and did not implement `ShiftDeadlines`. On `Arena.ShiftAll(deltaMS)`, `hits` were not shifted, causing passive stacks within the 2000ms window to drop on pause/resume.

### Low
3. **Non-deterministic map iteration in `syncCooldownSlots` (`gilgamesh.go:63`)**:
   - Ranging over `gilgameshSlots` map to populate `OrderedMap` should use an ordered slice `[]int{0, 1, 2, 10}`.
4. **Dead dummy line `var _ = math.Abs` (`gilgamesh.go:277`)**:
   - Unused `math` import and dummy variable can be removed.

---

## Fixes Applied

1. Changed `gilMark.hits` in `server-go/internal/domain/tanks/gilgamesh.go` from `[]int64` to `[]arena.Deadline` and implemented `ShiftDeadlines(deltaMS int64)` on `*GilgameshBehavior` to shift active hit deadlines in `t.marks` (without double-shifting `f.end`, `cast.begin`, or `cast.end`, which are registered on `a.Deadlines`).
2. Updated `stepField` in `server-go/internal/domain/tanks/gilgamesh.go` to snapshot alive, enemy, `IsAreaTargetable(ar, dueMS)` targets before the distance/hit loop, matching Python `enemies(self, area=True)`.
3. Updated `syncCooldownSlots` in `server-go/internal/domain/tanks/gilgamesh.go` to iterate `[]int{0, 1, 2, 10}` deterministically, guarded `target != nil` in `OnTargetDeath`, and removed `var _ = math.Abs` and the unused `"math"` import.
4. Updated `server-go/internal/domain/tanks/gilgamesh_parity_test.go` to fix the inverted stealth assertion (verifying both unrevealed `358902` miss and revealed `40109`+`358902` hit) and added full lifecycle coverage (`TestGilgameshSlot0RejectEFieldStealthSpaceWeaponsAndRShield`, `TestGilgameshPassive7HitsConstantSlowAndShiftAll`, `TestGilgameshSpaceWindupCCImmunityInterruptSilenceDeathRespawn`, including `ShiftAll` pause/resume and `ValidateNoUnregisteredTimeFields`).

---

## Shared-File Issues (Deferred to Phase 3)
- None found for Gilgamesh's kit. `actor.go` (`362107` constant `-0.5` slow override, `HandleInput`/`executeCast`/`HandlesSlot0Cast`, `SkillSealed` bitmask, `AddBuffShield`), `factory.go` (`piercingStep`, `emitCooldownSlot`), and `packets.go` (`EncodeCooldown`) match Python.

---

## Known Python Bugs (ADR-0005)
1. **E slow (`362203`) locked at `stacks=1` (`gilgamesh_actions.py:112`)**: Passes `stacks=1` instead of letting `362203` stack up to 5 (`iStackCount=5`, `iStackAdd=-0.06`), keeping E slow constant at `-30%`. Ported faithfully in Go (`Stacks: 1, HasStacks: true`).
2. **Dead `'gil_sweep_end'` event handler (`gilgamesh_actions.py:144-145`)**: Never queued because `gil_weapon` calls `_end_sweep` at `index == 39`.
3. **Object template `362403` reuse (`gilgamesh_actions.py:74`)**: Uses buff ID `362403` as the 500ms visual object template ID on passive 7-hit trigger. Ported faithfully in Go.

---

## Skill Description vs Python Discrepancies
1. **Passive (`[362101]` vs `[362401]` vs Python)**:
   - `[362101]` XML describes 7 skill hits in 2s -> 50% slow for 2s + 3s lockout, and active 3s shield/atk/speed buffs.
   - `[362401]` XML describes 5 skill hits in 2s -> 15% missing-HP true damage (`EffectTemplate[362109]`) + 100% decaying slow for 1.5s (`BuffTemplate[362107]`) + 3s lockout (`BuffTemplate[362108]`), and active 4s shield/atk/speed buffs.
   - Python implements **7 hits** in 2s -> constant **50% slow for 2s** (`duration=2000`, `tank_actions.py:486-491`), **no true damage**, **no 3s lockout (`362108`)**, and **4s** R active duration (`BuffTemplate[362401, 362402, 362403]` `iPersistTime=4000`, though `BuffTemplate[362402].szBuffDesc` text still says 3s).
2. **E (`[362201]` / `EffectTemplate[362202]` / `BuffTemplate[362203]` vs Python)**:
   - `[362201]` XML states 50% reduced damage vs buildings (`nBuildingAmend=50`), and `BuffTemplate[362203]` defines 5-stack slow (`-0.3` + `-0.06/stack`). Python does not apply a 50% building damage modifier and forces `stacks=1` (-30% slow, matching `[362201]` description).
3. **Space (`[362301]` vs Python)**:
   - XML describes 0.3s charge + 4s continuous attack of 40 weapons (`iReadyTime=300, iCount=40, iInterval=100`). Python fires weapon 0 at `now+400` and weapon 39 at `now+4300` (buffs `362302/362303/362304` last 4300ms).
