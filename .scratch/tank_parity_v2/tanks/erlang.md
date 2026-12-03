# Tank Parity Report: `erlang` (`10000087`, `ErlangActions`)

- **Python Oracle**: `server/domain/actions/erlang_actions.py` (`ErlangActions`, tank ID `10000087`)
- **Go Implementation**: `server-go/internal/domain/tanks/erlang.go` (`ErlangBehavior`)
- **Go Tests**: `server-go/internal/domain/tanks/erlang_parity_test.go`
- **Cross-Repo References**:
  - `server/domain/actions/registry.py:71` (`10000087: ('erlang_actions', 'ErlangActions')`)
  - `server/domain/bots/bot_ai15.py` (`ERLANG = 10000087`, uses `361403` mark, `361201` E2 recast, `phase` / `phase_end`)
  - `server/domain/bots/bot_teamwork.py:101`
  - `server-go/internal/domain/arena/actor.go:1810` (`361112` reduces incoming shields by 30% in `AddBuffShield`)
  - `server-go/internal/domain/bots/profiles.go:82,126,331`, `profiles_ai01_20.go:359,1710,2874`
- **XML Reference**: `TankBaseTemplate_table.xml` (`10000087`), `SkillTemplate_table.xml` (`361100`, `361101`, `361201`, `361301`, `361401`, `361501`, `361601`, `361701`, `361801`), `BuffTemplate_table.xml` (`361101`-`361901`)

---

## Function Parity Table

| Python Function | Go Counterpart | Status | Notes |
|---|---|---|---|
| `ErlangActions.__init__` | `newErlangBehavior` | `match` | Initializes `phase = 1`, `dog = nil`, `ready = nil`, `phaseEnd/phaseGap` cleared. |
| `ErlangActions._cooldown` | `emitCD`, `CooldownPacket` | `match` | Swaps slot 1 to `361801` (`end=0`) while `dog != nil && HasBuff(361201)`, and slot 2 to `361601`/`361701` (`end=phaseGap`) when `phase > 1`; emits `1579` when `changed && id==1`, else `1572`. |
| `ErlangActions.on_spawn` | `OnSpawn`, `syncCooldownSlots` | `diff` | `syncCooldownSlots` iterates `erlangSlots` map (`range map`) instead of deterministic slot slice; `OnSpawn` registers deadlines, resets state, applies `361101`/`361102`, emits `1579` for slots 1 & 2. |
| `ErlangActions.interrupt` | `Interrupt` | `match` | Clears `ready`; if `slot == 2`, resets `phase=1`, clears `phaseEnd`, sets slot 2 CD `now+500`, removes `361303`/`361603`, emits `1583` (`cast.skill`) + CD `1579`/`1572`; else emits `1583` (`361801`). |
| `ErlangActions.on_control` | `OnControl` | `diff` | `OnControl` only looks up `buffRow(e.cat, ...)` with default `0` instead of falling back to `buff.EffectType` when `cat == nil`. |
| `ErlangActions._drop_dog` | `dropDog` | `match` | Clears `dog`, removes `361201`, emits slot 1 CD (`true`, `false`). |
| `ErlangActions.update` | `Update` | `diff` | `e.phaseEnd.Active && nowMS >= e.phaseEnd.AtMS` skips reset if `e.phase > 1 && !e.phaseEnd.Active`; Python `now >= self.phase_end` resets whenever `phase_end == 0`. |
| `ErlangActions._hit` | `hitTarget` | `match` | Checks `361403` mark from `self.ID`, deals primary damage, checks `current = Alive && Generation == gen`, applies mark bonus (`0.45*power`, `361901`, `1.5% MaxHP` heal, `10%` remaining E CD reduction via `pycompat.Round`), applies `361111`/`361112` to target and `361113`/`361114` to self, and missing-HP heal (`15%` player / `7.5%` NPC/summon/map-object). |
| `ErlangActions._bullet_hit` | `HandleFlight` callback | `match` | For `361701` tracks per-`(target.ID, target.Generation)` hit count in shared `Context`, scales `raw * 0.75^idx`, sets `heal = (idx == 0)`. |
| `ErlangActions._flight` | `HandleFlight` | `match` | Expires `361501` if `!self.Alive || proj.SourceGeneration != self.Generation`; runs `piercingStep` (`pierce = template != 361100`, radius `36`); drops dog when `361501` finishes or is unregistered. |
| `ErlangActions._event` (`erlang_landing`) | `queueLanding` | `match` | Polls every 20ms while `361402` is active; when expired naturally (`BuffVersion == ver`), applies `361406`; skips if cleansed/replaced/dead/respawned. |
| `ErlangActions._event` (`erlang_ready`, slot 1) | `Cast` inline closure | `diff` | **Missing `!tgt.IsAreaTargetable(ar, dueMS)`** in E2 blink AoE loop (and snapshots after loop start instead of `enemies(self, area=True)`). |
| `ErlangActions._event` (`erlang_ready`, slot 2) | `Cast` inline closure | `diff` | **Missing `!tgt.IsAreaTargetable(ar, dueMS)`** in Space phase 1/2 cone AoE loop. |
| `ErlangActions.cast` (slot 0) | `Cast` (slot 0) | `match` | Rejects `start == dest`; sets `cooldowns[0] = now + fire_interval`; shoots `361100` basic physical projectile with `Power = iAttack`. `HandlesSlot0Cast() == true` prevents generic fallback. |
| `ErlangActions.cast` (slot 1) | `Cast` (slot 1) | `match` | First cast throws `361501` (`1.12*power`, `through_walls=True`), applies `361201`, sets `8000ms` CDR; second cast (`second`) enters 50ms `ready` (`361801`), removes `361201`, emits `ready=1` skill event and CD packets. |
| `ErlangActions.cast` (slot 10) | `Cast` (slot 10) | `diff` | **Missing `!tgt.IsAreaTargetable(a, nowMS)`** in R AoE loop (hits stealthed/untargetable/stasis enemies). |
| `ErlangActions.cast` (slot 2) | `Cast` (slot 2) | `match` | Phase 1 sets `15000ms` CDR; phases 1/2 remove `361303`/`361603`, enter 100ms `ready` (`361301`/`361601`); phase 3 resets `phase=1`, fires 3 `361701` rays at `-15, 0, +15` deg (`2*power`, `through_walls=True`, shared hit counter). |
| `TankActions` interface hooks | `HandlesSlot0Cast`, `IsReady` | `match` | `HandlesSlot0Cast() == true`, `IsReady() == (e.ready != nil)`. |

---

## Go-vs-Python Findings

### High Severity
1. **Missing `IsAreaTargetable` filtering in all three AoE loops (`erlang.go:325`, `erlang.go:363`, `erlang.go:398`)**:
   - In Python `erlang_actions.py:204, 211, 286`, E2 blink (`361801`), Space phases 1 & 2 (`361301`/`361601`), and R (`361401`) all iterate `enemies(self, area=True)` (`melee_common.py:79-86`), which excludes any enemy where `not a.is_area_targetable()` (stealth `358902` without true sight, stasis, `UntargetableFlag`, or behavior-specific untargetability).
   - In Go `erlang.go`, all three loops only checked `!tgt.Alive || tgt.Camp == self.Camp`, hitting stealthed/stasis/untargetable enemies! Moreover, `erlang_parity_test.go:90-98` explicitly asserted the buggy Go behavior (`R hits stealthed p2`). Verified directly against the Python oracle (`BattleArena`), R does NOT hit stealthed `p2`.
   - Also, Python snapshots `enemies(self, area=True)` before the loop and evaluates `target.position_at(now)` inside the loop; Go should match this snapshot pattern for re-entrancy parity.

### Low / Medium Severity
2. **Non-deterministic map iteration in `syncCooldownSlots` (`erlang.go:52`)**:
   - `for slot, skillID := range erlangSlots` iterates a Go map when inserting cooldown slots into `OrderedMap`. Should iterate fixed slice `[]int{0, 1, 2, 10}`.
3. **`OnControl` missing fallback to `buff.EffectType` when `cat == nil` (`erlang.go:137`)**:
   - `rowInt(buffRow(e.cat, buff.TemplateID), "nEffectType", 0)` returns `0` if `e.cat == nil`; should fall back to `buff.EffectType`.
4. **`Update` `phaseEnd` inactive guard (`erlang.go:163`)**:
   - `e.phaseEnd.Active && nowMS >= e.phaseEnd.AtMS` will not reset `e.phase > 1` if `e.phaseEnd` is inactive, whereas Python checks `now >= self.phase_end` (`0`). Should check `!e.phaseEnd.Active || nowMS >= e.phaseEnd.AtMS`.
5. **`queueLanding` captures `*arena.TankActor` across re-queues (`erlang.go:243,251`)**:
   - Only uses `ownerID := self.ID`; passing `ownerID int` directly is cleaner.

---

## Fixes Applied
1. Extracted `erlangAreaEnemies(a *arena.Arena, self *arena.TankActor, nowMS int64) []*arena.TankActor` matching Python `enemies(self, area=True)` (`Alive && Camp != self.Camp && IsAreaTargetable(a, nowMS)`) and applied it in E2 blink (`361801`), R (`361401`), and Space phases 1 & 2 (`361301`/`361601`).
2. Replaced `range erlangSlots` in `syncCooldownSlots` with deterministic ordered slice `[]int{0, 1, 2, 10}`.
3. Added `buff.EffectType` fallback in `OnControl` when `buffRow(e.cat, ...)` is nil.
4. Changed `Update` phase expiry condition to `!self.Alive || !e.phaseEnd.Active || nowMS >= e.phaseEnd.AtMS`.
5. Updated `queueLanding` to pass `ownerID int` directly instead of retaining `*arena.TankActor` across re-queues.
6. Updated `server-go/internal/domain/tanks/erlang_parity_test.go` with `TestErlangSlot0RejectStealthSkipDogBlinkSpacePhasesAndR` and `TestErlangCCInterruptDeathRespawnAndShiftAll` covering the full lifecycle (`HandleInput` C510/C503, stealth exclusion, R knockup/landing/cleanse/mark proc + 10% E CDR, E1/E2 dog blink + CooldownPacket swap + dog expiry, Space 3-phase flow + phaseGap + triple-ray falloff verified against Python oracle `3374.000`/`1794.707`, CC interrupt `1583`, death/respawn, and `ShiftAll`).

---

## Shared-File Issues (Deferred to Phase 3)
- `server-go/internal/domain/arena/actor.go:3493-3497`: `HandleInput` for `MsgCBattleSkill` truncates `pos := t.PositionAt(nowMS)` to `geometry.IntPoint{X: int(pos.X), Y: int(pos.Y)}` (and `int(...)` truncates toward zero rather than keeping float precision), whereas Python `tank_actions.py:1844` passes float `self.position_at(now)` to `cast()`. (Shared file; not modified per boundary rule.)

---

## Known Python Bugs (ADR-0005)
1. `ErlangActions.interrupt` (`erlang_actions.py:52`) unconditionally overwrites `self.cooldowns[2] = now + 500` when interrupted during Space phase 1 or phase 2 windup, shortening the 15s (or CDR-adjusted) cooldown started in phase 1 to 500ms. Ported faithfully in Go (`erlang.go:121`).
2. `ErlangActions.cast` (`erlang_actions.py:236`) checks `phase = self.phase if slot == 2 and now < self.phase_end else 1`, which in a direct `cast()` call at `now >= self.phase_end` before `update()` runs would leave `self.phase > 1` when `self._cooldown(2)` runs. Ported faithfully in Go.

---

## Skill Description vs Python Discrepancies

| Skill / Buff | XML Description / Template | Python (`erlang_actions.py`) |
|---|---|---|
| `361401` / `361101` / `361403`-`361405` | `361401` `szDesc` & `BuffTemplate` `361403`/`361404`/`361405` say **3s** (`iPersistTime=3000`), **100%** bonus physical damage, **6%** MaxHP heal, **10%** E CDR. Meanwhile `361101` `szDesc` says **5s**, **45%** bonus physical damage, **1.5%** MaxHP heal. | Python uses **5000ms** (`duration=5000`) for `361403`/`361404`/`361405`, **45%** (`D('.45')`) bonus physical damage, **1.5%** (`D('.015')`) MaxHP heal, AND **10%** remaining E CDR (`361401` + `361101` hybrid). |
| `361101` / `361111` | `361101` `szDesc` mentions reducing "物理装甲与能量护盾" (physical armor and energy shield) by 30%, while `361111` has `nTypeParam=2` (all armor: `iArmor` and `iEgArmor`) and `361112` has `nTypeParam=21` + shield receive reduction. | Python applies `361111` (`iArmor`/`iEgArmor` -30%) and `361112` (healing & shields received -30%). |
| `361305` (Space 1/2 slow) | `BuffTemplate` `361305` has `iPersistTime=2000`, while `361301`/`361601` `szDesc` says **1.5s**. | Python explicitly passes `duration=1500`, matching `szDesc`. |
| `361701` (Space 3 triple ray) | `361701` `szDesc` says multiple hits deal reduced damage without specifying the exact percentage. | Python scales each subsequent hit on the same `(target.id, target.generation)` by `0.75 ** index` (100%, 75%, 56.25%) and only heals on `index == 0`. |
| `361201` (E recast buff) | `BuffTemplate` `361201` has `iPersistTime=2000`, while dog `361501` `iLifeTime=1000`. | Python removes `361201` via `_drop_dog` as soon as dog finishes (`1000ms`), capping the recast window at the dog's flight duration. |
| `361801` / `361401` AoE radius | `361801` has `iRange=2000, iSelectRange=2000`; `361401` has no `iRange` in XML. | Python uses `192` radius around Erlang for both `361801` and `361401`. |
