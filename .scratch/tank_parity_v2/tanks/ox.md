# Tank Parity Review Report: Ox (`tank_ox`, `10000103`)

- **Python oracle**: `server/domain/actions/ox_actions.py` (`OxActions`)
- **Go implementation**: `server-go/internal/domain/tanks/ox.go` (`OxBehavior`)
- **Go tests**: `server-go/internal/domain/tanks/ox_parity_test.go`
- **XML references**: `TankBaseTemplate_table.xml` (`10000103`), `SkillTemplate_table.xml` (`378100`–`378501`), `BuffTemplate_table.xml` (`378111`–`378505`)

---

## Function Parity Table

| Python (`OxActions`) | Go (`OxBehavior`) | Status | Notes |
|---|---|---|---|
| `SLOTS` | `oxSlots` | `match` | `{0: 378100, 1: 378201, 2: 378301, 10: 378401}` |
| `__init__` | `NewOxBehavior` / `Init` | `match` | `rCount=2`, `rNextCharge=0`, `received=0`; `Init` registers `&t.rNextCharge` |
| `_cooldown` | `CooldownPacket` / `emitCD` | `diff` | `emitCD` checks `a.ActiveCaster == self` and suppresses `1572` packets during `Update()` (`Arena.Tick` sets `ActiveCaster=self`) |
| `on_spawn` | `OnSpawn` | `diff` | Go resets `t.rCount = 2` and `t.rNextCharge.Clear()` on every respawn; Python preserves `r_count`/`r_next_charge` across respawns |
| `attr_bonus` | `AttrBonus` | `match` | Cancels `378131` XML +5%/stack attr 6 and adds +10%/stack attr 7 |
| `_enemies` | `areaEnemyTargets` / inline filter | `diff` | `cry` filters enemies inside loop rather than snapshotting upfront; `ox_ready` `slot==2` checks strip pre-loop |
| `_cry` | `cry` | `match` | Emits `378501` skill scene, applies `378131`/`378502`, deals `0.5 * (1 + 0.15*stacks)` physical dmg, applies `378503`/`378505` |
| `on_damage` | `OnDamage` | `match` | Accumulates `hp_loss` (excluding shield absorb), triggers `_cry` per `0.1 * max_hp` threshold while alive |
| `_speed` | `SpeedOverride` | `match` | Returns `0, true` when `ready != nil \|\| dash != nil` |
| `blocked` | `Blocked` | `match` | Blocks when `ready != nil \|\| dash != nil` or `BaseBehavior.Blocked` |
| `_finish_dash` | `finishDash` | `diff` | Iterates `ActorsInOrder()` (by ID) instead of `cast['held']` insertion/hit order |
| `interrupt` | `Interrupt` | `diff` | Calls `emitCD` which is suppressed when `Interrupt` is called from `Update` (`ActiveCaster == self`) |
| `update` | `Update` | `diff` | `emitCD(10)` is outside loop and suppressed by `ActiveCaster == self`; `for t.rCount < 2` differs if `rCount >= 2` |
| `_shield` + `_event('ox_convert')` | `Cast` case `1` shield/convert | `diff` | Queues 5 `ox_convert` ticks *after* `AddBuffShield(378202)`, reversing same-tick heap order at `T+4000` so the 5th conversion never fires; re-indexes `c2.Shields[idx]` after `RestoreHP` |
| `_dash_tick` | `stepDash` | `diff` | `tgt.SetMotion(..., 0, 1, ...)` passes `dir=0` instead of `dir=8`, emitting an extra bogus `MoveEvent` |
| `_event('ox_periodic')` | `stepPeriodic` | `match` | Checks `Alive` & `Generation`, re-queues `+3000ms`, calls `cry` |
| `_event('ox_after_cc')` | `Cast` case `2`/`10` queued callback | `match` | Checks `Alive`, `Generation`, `BuffVersion`, applies `(378302,378303)` 2500ms or `(378411,378412,378413)` 2000ms |
| `_event('ox_ready')` | `Cast` windup callback | `diff` | `slot==1` passes `dir=0` to `SetMotion` and pre-rounds `dDest` via `aimedPoint`; `slot==10` samples `tPos` after `ApplyBuff(378402)` and passes `dir=0` to `SetMotion` |
| `cast` | `Cast` | `match` | Guard order, slot 0 `Shoot`, slot 10 charge consume/regen, `_cry`, `PrepareDisplacement`, `300`/`1000`ms windup, `ready=1` skill scene |
| `HandlesSlot0Cast`, `IsReady` | `HandlesSlot0Cast`, `IsReady` | `match` | Required arena capability hooks |
| *(deadline shifting)* | `ShiftDeadlines` | `diff` | Registers `&cast.previous` in `a.Deadlines` on every cast instead of shifting active `ready.previous`/`dash.previous` via `ShiftDeadlines` |

---

## Go-vs-Python Findings

### High
1. **`OnSpawn` resets R charges (`rCount` / `rNextCharge`) on respawn** (`server-go/internal/domain/tanks/ox.go:117-118`)
   - Python (`ox_actions.py:17-21, 32-35`) initializes `r_count = 2` and `r_next_charge = 0` only in `__init__`, and does NOT reset them in `on_spawn`. On respawn, Ox keeps his remaining R charges and active recharge deadline.
   - Go `OnSpawn` sets `t.rCount = 2` and `t.rNextCharge.Clear()`, granting full 2 charges on every respawn.
2. **Same-tick heap order at `T+4000` breaks the 5th E shield-to-HP conversion** (`server-go/internal/domain/tanks/ox.go:408-438`)
   - Python (`ox_actions.py:139-146`) queues the 5 `ox_convert` events (`now + 800*1..5`) *before* `self.add_shield(378202, ...)`, so at `T+4000` the 5th conversion heals Ox for the final 5% MaxHP before `unbuff` expires `378202`.
   - Go calls `cur.AddBuffShield(ar, 378202, ...)` first (queuing `unbuff` at `dueMS+4000`) and queues the 5 conversion events after. At `dueMS+4000`, `unbuff` removes `378202` before the 5th conversion runs, losing 5% MaxHP healing on every unbroken E shield.
   - Additionally, Go checks `c2.Shields[idx].Remaining.Sign() == 0` after `c2.RestoreHP(...)`; tracking `newRem.Sign() == 0` locally avoids re-indexing `c2.Shields[idx]`.
3. **`emitCD` suppresses `1572` cooldown packets during `Update()`** (`server-go/internal/domain/tanks/ox.go:101-104`, `248-264`)
   - `Arena.Tick` (`arena.go:926`) sets `a.ActiveCaster = actor` (with `a.CurrentSlot = -1`, `a.DamageContextID = 0`) around `actor.Update(a, nowMS)`.
   - Because `emitCD` returns early whenever `a.ActiveCaster == self`, both R charge regeneration (`slot=10`) and sealed-windup interrupt (`slot=2`) inside `OxBehavior.Update` fail to emit `1572` cooldown packets.
   - Also in `Update`, `t.emitCD(a, self, 10)` is placed outside the charge-regen loop instead of once per regenerated charge like Python (`ox_actions.py:131-136`).

### Medium
4. **`SetMotion` passes `dir=0` instead of `dir=8` in 3 places, emitting duplicate bogus `MoveEvent`s** (`server-go/internal/domain/tanks/ox.go:301, 404, 518`)
   - `TankActor.SetMotion` (`actor.go:645`) emits a `MoveEvent{X: startPt.X, Y: startPt.Y, Speed: speed, Direction: dir, Kind: kind}` whenever `dir != 8`, and `SyncSpeed` (`actor.go:1757`) re-uses `t.Motion.Direction` when resuming a dash tween.
   - Python `_set_motion` emits no `MoveEvent`; `OxActions` emits only `MoveEvent(Dest, 360, kind, direction=8)`. Passing `dir=0` causes Go to emit an extra `MoveEvent(Start, dir=0)` before `emitMoveScene(..., Dest, 360, kind)` (`dir=8`).
5. **`finishDash` iterates `ActorsInOrder()` instead of `cast.held` insertion order & per-cast `RegisterDeadline`** (`server-go/internal/domain/tanks/ox.go:217, 383`)
   - Python `cast['held']` is a `dict` in hit order, so `_finish_dash` emits `MoveEvent(..., 0, 5)` for carried enemies in hit order rather than sorted ID order.
   - Registering `&cast.previous` in `a.Deadlines` on every cast appends indefinitely; shifting `t.ready.previous` and `t.dash.previous` via `OxBehavior.ShiftDeadlines` avoids stale pointer accumulation while keeping `&t.rNextCharge` registered in `Init`.

### Low
6. **Minor snapshot/rounding differences in `cry` and `ox_ready`** (`server-go/internal/domain/tanks/ox.go:162, 403, 455, 514`)
   - `cry` should snapshot `areaEnemyTargets(a, self, center, 240, nowMS)` upfront like Python `_enemies(center, 240, now)`.
   - `ox_ready` `slot==1` should compute `geometry.PointAt(cStart, cast.dest, math.Min(1.0, 408.0/math.Max(1.0, geometry.Dist(cStart, cast.dest))))` without pre-rounding via `aimedPoint`.
   - `ox_ready` `slot==2`/`10` should snapshot `areaEnemyTargets` upfront, capture `pos := tgt.PositionAt(dueMS)` at the top of the loop before `dealSchoolDamage` / `ApplyBuff`, and check the `slot==2` strip filter on `pos` inside the loop (matching Python).

---

## Fixes Applied

All fixes applied in `server-go/internal/domain/tanks/ox.go` and verified in `server-go/internal/domain/tanks/ox_parity_test.go`:

1. **Respawn R-charge preservation (`Init`, `OnSpawn`)**: Removed `t.rCount = 2` and `t.rNextCharge.Clear()` from `OnSpawn` (keeping `rCount: 2` in `NewOxBehavior` and calling `t.syncRCharge(self)` in both `Init` and `OnSpawn`), so R charges and active recharge deadlines persist across death and respawn like Python.
2. **Same-tick E shield conversion order (`Cast` slot `1` windup callback)**: Queued the 5 shield-to-HP conversion events (`+800..+4000ms`) *before* `AddBuffShield(378202, ...)` using a shared `convVer` updated after `AddBuffShield`, ensuring the 5th conversion at `T+4000` heals the final 5% MaxHP before `unbuff` expires `378202`, and checked `newRem.Sign() == 0` locally before `RestoreHP`.
3. **`emitCD` and `Update()` cooldown packets**: Updated `emitCD` to only suppress when `a.ActiveCaster == self && a.CurrentSlot == slot && a.DamageContextID != 0` (so `Update()` during `Arena.Tick` emits `1572` for R charge regeneration and sealed-windup interrupts), and aligned `Update()` loop to emit `1572` per regenerated charge.
4. **MoveEvent `Direction: 8` parity (`emitOxMoveScene` & `SetMotion`)**: Passed `dir = 8` to all three `SetMotion` calls (`stepDash`, `Cast` slot `1`, `Cast` slot `10`) to eliminate duplicate `dir=0` `MoveEvent`s, and added local `emitOxMoveScene` setting `Direction: 8` matching Python `combat_protocol.move_event`.
5. **Deterministic carried-actor order & `ShiftDeadlines`**: Added `heldOrder []int` on `oxCast` so `finishDash` releases carried actors in exact hit order; implemented `OxBehavior.ShiftDeadlines` to shift `t.ready.previous` and `t.dash.previous` cleanly without per-cast `RegisterDeadline` accumulation.
6. **Target snapshot & rounding parity (`cry`, `AttrBonus`, `ox_ready`)**: Updated `AttrBonus` and `cry` to use `BuffByTemplate` and `areaEnemyTargets` upfront; updated `ox_ready` `slot==1` to use `geometry.PointAt` directly without pre-rounding and `slot==2`/`10` to snapshot `areaEnemyTargets`, sample `pos := tgt.PositionAt(dueMS)` before `dealSchoolDamage`/`ApplyBuff`, and filter `slot==2` strip on `pos` inside the loop.

---

## Shared-File Issues (Deferred to Phase 3)

1. **`server-go/internal/domain/tanks/kit_helpers.go` (`emitMoveScene`, lines 52–60)**:
   - `emitMoveScene` omits `Direction: 8` when constructing `arena.MoveEvent` (leaving `Direction: 0`), whereas Python `combat_protocol.move_event` always encodes `direction = 8`. (`ox.go` works around this locally via `emitOxMoveScene`.)
2. **`server-go/internal/domain/arena/actor.go` (`TankActor.Respawn`, lines 2107–2163)**:
   - Python `TankActions._respawn` (`tank_actions.py:1436`) emits `self._cooldown(slot)` (`1572`) for every slot in `self.cooldowns` when `human(self)` respawns. Go `TankActor.Respawn` does not emit slot cooldown packets on respawn (so Ox's preserved `rCount` / `rNextCharge` and other cooldowns are not re-synced to the client on respawn).

---

## Known Python Bugs (ADR-0005)

- None requiring divergence; Python behavior in `ox_actions.py` is faithfully ported (including retaining `r_count` / `r_next_charge` across death/respawn, counting only `hit.hp_loss` toward the 10% MaxHP passive threshold, and queuing `ox_convert` before `add_shield` so all 5 ticks convert at 800/1600/2400/3200/4000ms).

---

## Skill Description vs Python Discrepancies

1. **Passive War Cry Energy Armor (`378131` XML vs Python `OxActions.attr_bonus`)**:
   - `BuffTemplate_table.xml` `[378131]` has `nTypeParam=6` (physical armor), `fEffectValA=0.05`, `iStackAdd=0.05`, whereas `szBuffDesc` (`"能量装甲提升，持续5秒"`), `TankBaseTemplate_table.xml` `szKillerTips`, and `SkillTemplate_table.xml` `[378401]` `szDesc` state `+10%` energy armor per stack (`10` stacks max). Python explicitly subtracts `0.05 * stacks` from attr `6` and adds `0.1 * stacks` to attr `7` (`# User selected V1: +10% energy armor, not native +5% physical`).
2. **Space (`378301`) `szDesc2` and Post-Knockup Debuff Durations (`378302`, `378303`)**:
   - `SkillTemplate_table.xml` `[378301]` `szDesc2` mentions *"击退区域敌人，造成伤害并眩晕"* (knockback + stun), whereas `szDesc` and Python only knock up/stun (`378304`, 1.5s) without displacement.
   - `BuffTemplate_table.xml` `[378302]` and `[378303]` both have `iPersistTime=4000` (and `378303` `szBuffDesc` says `"持续2秒"`), whereas `378301` `szDesc` says **2.5s** after landing and Python explicitly passes `duration=2500` for both.
3. **R (`378401`) Post-Stun Debuff Durations & Descriptions (`378412`, `378413`)**:
   - `BuffTemplate_table.xml` `[378412]` and `[378413]` have `iPersistTime=3000`, `fEffectValA=-0.25`, and `szBuffDesc` saying `"降低15%..."`, whereas `378401` `szDesc` says 2s and 25% attack reduction and Python explicitly passes `duration=2000` with XML's `-0.25`.
4. **E (`378201`) Dash Duration vs `378211`**:
   - `BuffTemplate_table.xml` `[378211]` has `iPersistTime=1500` while Python dashes at `360 px/s` up to `408 px` (`1133 ms` max) without applying buff `378211`.
5. **Passive `on_damage` Threshold vs Shield Absorption**:
   - `SkillTemplate_table.xml` `[378401]` states *"承受生命值上限10% 都会自动对周围的敌方目标释放战吼"*; Python explicitly tracks `hit.hp_loss` only (`# User excludes damage absorbed by shields`).
