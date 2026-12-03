# Tank Parity Review Report: `elsa` (10000106)

- **Tank**: `elsa` (`key=tank_elsa`, `tank_id=10000106`, `class=ElsaActions`)
- **Python Oracle**: [`server/domain/actions/elsa_actions.py`](file:///opt/project/BangBang_Offline/server/domain/actions/elsa_actions.py)
- **Go Implementation**: [`server-go/internal/domain/tanks/elsa.go`](file:///opt/project/BangBang_Offline/server-go/internal/domain/tanks/elsa.go)
- **Go Tests**: [`server-go/internal/domain/tanks/elsa_parity_test.go`](file:///opt/project/BangBang_Offline/server-go/internal/domain/tanks/elsa_parity_test.go)

---

## Function Parity Table

| Python (`ElsaActions`) | Go (`ElsaBehavior`) | Status | Notes |
|---|---|---|---|
| `SLOTS`, `__init__` | `elsaSlots`, `newElsaBehavior` | `match` | `0:381100, 1:381201, 2:381301, 10:381401`; `rCount=2`, `rNextCharge=0`, `hitCaps={}` |
| `_cooldown` | `emitCD`, `CooldownPacket` | `diff` | Non-player-1 Space (`slot=2`) cast/cancel emitted duplicate `S1572` (`emitCD` + `executeCast`) |
| `on_spawn` | `OnSpawn` | `match` | Clears `ready`/`channel`/`hitCaps`, emits CD slot 2 (`changed=True`), applies `381101..381105` |
| `limit_hit` | `LimitHit` | `diff` | `hitCaps` keyed by `BulletID` (shared `attack_key`/`DamageContextID` missing in `arena`/`actor`) |
| `_mark` | `markTarget` | `match` | Applies `381111..381116` with explicit `duration=2000` |
| `on_skill_damage` | `OnSkillDamage` | `match` | Marks `source` and applies `381121`, `381122` when `self.Alive && HPLoss > 0` |
| `_hit` | `hit` | `match` | Checks `381114` + `BuffSource == self.ID`, `1.5x` raw, energy school, marks on HP loss, 25% `381131` + `381132 (500ms)` |
| `_speed` | `Speed` | `match` | Returns `0` while `ready != nil || channel != nil` |
| `blocked` | `Blocked` | `match` | Returns `true` while `ready != nil || channel != nil` |
| `interrupt` | `Interrupt` | `diff` | Duplicate `S1572` when called from `Cast` Space cancel for `self.ID != 1` |
| `on_control` | `OnControl` | `match` | Interrupts `ready` (mask 0 or `&2`) or `channel` (mask 0 or `&4`) on `nEffectType` 35/66 |
| `update` | `Update` | `diff` | Missing `hitCaps` pruning against active projectiles; missing `!b.End.Active` guard in channel silence scan |
| `_silences_space` | inline in `Update` | `match` | Checks `nEffectType in (35, 66)` and `mask == 0 || mask & 4 != 0` |
| `_event('elsa_e')` | `Cast` slot 1 closure | `diff` | Missing `tgt.IsAreaTargetable(ar, dueMS)`; knockback `SetMotion` used `dir=0` + `emitMoveScene` (`dir=0`), causing duplicate move event and wrong direction (`0` vs `8`) |
| `_event('elsa_ring')` | `Cast` slot 10 closure | `diff` | Missing `tgt.IsAreaTargetable(ar, dueMS)` |
| `_event('elsa_wave')` | `queueWave` | `diff` | Missing `tgt.IsAreaTargetable(ar, dueMS)` |
| `cast` | `Cast` | `diff` | Same Space `emitCD` duplication for `self.ID != 1`; registers dynamic `&cast.begin` into `a.Deadlines` instead of `ShiftDeadlines` |
| (Go-only helpers) | `HandlesSlot0Cast`, `IsReady`, `syncRSlot`, `syncCooldownSlots` | `extra-in-go` | Required by Go `TankActor` / `ExecuteCast` / `IsChannelingOrReady` contracts |

---

## Go-vs-Python Findings

### High
1. **Missing `IsAreaTargetable` filter in `elsa_e`, `elsa_ring`, and `elsa_wave`** (`elsa.go:331, 368, 414`):
   - Python uses `enemies(self, area=True)` (`melee_common.py:79-86`), which filters `a.is_area_targetable()`.
   - Go only checked `!tgt.Alive || tgt.Camp == cur.Camp`, hitting, freezing, and pushing stealthed (`358902` without true sight) or stasis targets.
   - `elsa_parity_test.go:90-104` also had an inverted assertion expecting R (`slot 10`) to hit stealthed `p2` (verified directly against Python `BattleArena`: `p2.is_area_targetable() == False` and `p2.hp` is unchanged).

### Medium
2. **`elsa_e` knockback emits duplicate `MoveEvent` with `Direction: 0` instead of single `MoveEvent` with `Direction: 8`** (`elsa.go:379-383`):
   - Python calls `target._set_motion(pos, dest, 480, now, kind=1)` (which emits no packet) and emits one `move_event(target.motion[1], 480, 1)` (`Direction: 8`).
   - Go passed `dir=0` to `tgt.SetMotion`, causing `SetMotion` (`actor.go:645`) to emit a `MoveEvent` at `pos`, and then called `emitMoveScene` which emitted a second `MoveEvent` at `Dest` with `Direction: 0`.
3. **Unbounded `e.hitCaps` map in `Update`** (`elsa.go:237-266`):
   - Python prunes `self.hit_caps` in `update()` to live flight events. Go never pruned `e.hitCaps` during `Update` (only cleared on `OnSpawn`).
4. **Duplicate `S1572` cooldown packet for `self.ID != 1` on Space (`slot 2`) cast/cancel** (`elsa.go:218, 395-397`):
   - `executeCast` (`actor.go:3543`) always emits `CooldownPacket` (`S1572`), so calling `e.emitCD(a, self, 2, true)` inside `Cast`/`Interrupt` during `Cast` produced a duplicate `S1572` when `self.ID != 1`.

### Low
5. **Dynamic `&cast.begin` registration + `Update` buff check** (`elsa.go:254, 311`):
   - Registering `&cast.begin` per E/Space/R cast in `a.Deadlines` accumulates stale pointers over long matches; implementing `ShiftDeadlines(deltaMS int64)` to shift `e.ready.begin` and `e.channel.begin` avoids leaking entries in `a.Deadlines`.
   - `Update` channel-silence loop checked `b.End.AtMS <= nowMS` without `!b.End.Active` or `b.EffectType` fallback.

---

## Fixes Applied

1. Added `!tgt.IsAreaTargetable(ar, dueMS)` to `elsa_ring`, `elsa_e`, and `elsa_wave` target loops in [`server-go/internal/domain/tanks/elsa.go`](file:///opt/project/BangBang_Offline/server-go/internal/domain/tanks/elsa.go).
2. Updated `elsa_e` knockback in [`server-go/internal/domain/tanks/elsa.go`](file:///opt/project/BangBang_Offline/server-go/internal/domain/tanks/elsa.go) to pass `dir = 8` to `tgt.SetMotion(...)` and emit a single `arena.MoveEvent` with `Direction: 8`, `Kind: 1`, `Speed: 480` at `intPoint(tgt.Motion.Dest)`.
3. Added `hitCaps` pruning against `a.ActiveProjectiles()` and `!b.End.Active` / `b.EffectType` fallback in `ElsaBehavior.Update`.
4. Eliminated duplicate `S1572` emission on `slot == 2` cast/cancel when `self.ID != 1` during `executeCast`.
5. Implemented `ElsaBehavior.ShiftDeadlines(deltaMS int64)` for `e.ready.begin` / `e.channel.begin` instead of registering dynamic per-cast `Deadline` pointers into `a.Deadlines`.
6. Updated [`server-go/internal/domain/tanks/elsa_parity_test.go`](file:///opt/project/BangBang_Offline/server-go/internal/domain/tanks/elsa_parity_test.go) to fix the inverted stealth assertion (verifying stealthed `p2` is skipped and unstealthed `p2` is hit) and added full E2E lifecycle tests (`TestElsaSlot0RejectStealthFilterRChargesAndSpaceCancel`, `TestElsaPythonOracleValuesEKnockbackSpaceWavesAndShiftAll`, `TestElsaLimitHitOnSkillDamageOnControlBuildingAndRespawn`).
7. Verified `gofmt -l` is empty and `go build ./internal/domain/tanks/...` + `elsa_parity_test.go` typechecking pass with zero errors (`go test -run TestElsa` is blocked only by transient compile errors in sibling parallel test files `dracula_parity_test.go`, `diaochan_parity_test.go`, `edwina_parity_test.go`, `erlang_parity_test.go`).

---

## Shared-File Issues (Deferred to Phase 3)

1. **`server-go/internal/domain/arena/actor.go:1499-1518` (`ApplyBuff`)**: Buff `381203` has XML `nTypeParam=10`, so `isSlow` evaluates to `false` in `actor.go`, causing `CCImmune(a, false, nowMS)` to wrongly block `381203` on `nEffectType=54` (unstoppable) targets. Python `tank_actions.py:597` passes `slow=(effect == 201)` (`True`), so `381203` is not blocked by unstoppable (`54`).
2. **`server-go/internal/domain/arena/actor.go:2887, 3264` & `arena.go:908-911` (`FlightProjectile`, `DamageOptions`, `Step`)**: Go passes only per-projectile `BulletID: proj.ID` instead of a shared `attack_key` across simultaneous pellets (guild extra shots, map ammo 105, shotguns) and does not populate `DamageContextID` for queued events (`opts.BulletID == 0`), so simultaneous pellets or multi-hit AoE callbacks cannot share one 15% `LimitHit` cap as in Python.
3. **`server-go/internal/domain/arena/actor.go:3543-3545` (`executeCast`)**: Unconditionally emits `CooldownPacket` (`S1572`) whenever `Cast` emits packets and `CooldownPacket` returns non-nil; for `self.ID == 1` on `slot == 2`, Python emits only `S1579`, whereas Go emits both `S1579` (from `emitCD`) and `S1572` (from `executeCast`).
4. **`server-go/internal/app/battle/shared.go`**: Python `battle_persistence.py:590, 762-769` emits Elsa's `381301` ready-pose `SkillEvent` and `changed=True` cooldowns on reconnect while `channel` is active; Go's reconnect snapshot does not emit the `381301` channel presentation.

---

## Known Python Bugs (ADR-0005)

1. **`limit_hit` does not check `has_buff(381102, now)`**: `ElsaActions.limit_hit` (`elsa_actions.py:43-47`) caps all hits at `0.15 * max_hp` unconditionally (though `381102` is permanent/non-cleansable with `iDeadExist=1`).
2. **`elsa_ring` lacks `pk['finished']` early-return and `alive`/`generation` guard**: `elsa_actions.py:166-181` still spawns `381403` and loops enemies if Elsa died during the 650ms delay (and relies on `damage()` returning early if `finished`).
3. **`elsa_wave` lacks `pk['finished']` early-return**: `elsa_actions.py:191-199` relies on `damage()` returning early when `pk['finished']` becomes true mid-loop.
4. **R outer-ring vulnerability `381415` applied after `_hit`**: `elsa_actions.py:176-180` applies `381412` before `_hit` and `381415` after `_hit`, so a single R cast's outer-ring damage does not gain the +10% incoming damage bonus from itself.

---

## Skill Description vs Python Discrepancies

1. **`[381101] 寒冰护体` vs `[381401] 冰霜之环` passive freeze & vulnerability**: `[381101]` XML says freeze lasts `1秒` and increases incoming damage by `15%`, whereas `[381401]` XML says `0.5秒` and `10%`. Python (`elsa_actions.py:68-70`, `tank_actions.py:1205-1212`) implements `0.5秒` (`381131`/`381132` duration 500ms) and `10%` (`D('.1')`).
2. **`[381201] 冰冻之息` / `BuffTemplate 381204`**: Skill XML says "造成的伤害降低25%", while `381203` buff desc says "攻击力降低25%" and `381204` has `nTypeParam=1, fEffectValA=-0.25`. Python applies `381204` as a 25% outgoing damage reduction in `damage()` (`tank_actions.py:1029-1030`), not as an attack stat reduction in `attr_bonus()`.
3. **`[381301] 冰天雪地` `szDesc2` & `[381501]` `iCoolTime`**: `szDesc2` mentions "有几率冻结目标" (only occurs via passive `381101` on marked targets); `[381501]` XML has `iCoolTime=8000`, unused in Python (cancel is locked for 1000ms and reverts to slot 2's 25000ms cooldown).
4. **`[381401] 冰霜之环` `iSelectRange=144` vs `168`/`72`**: XML sets `iSelectRange=144`, while Python uses `168` outer radius and `72` inner radius.
5. **`BuffTemplate 381111..381116` `iPersistTime=2500` vs `duration=2000`**: XML rows have `iPersistTime=2500`, while skill text says `2秒` and Python passes `duration=2000`.
6. **`BuffTemplate 381132` `iPersistTime=1000` vs `duration=500`**: XML row has `iPersistTime=1000`, while Python passes `duration=500`.
