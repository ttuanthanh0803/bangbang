# Tank Parity Report: `sniper` (`10000101` / `SniperActions`)

- **Python oracle**: `server/domain/actions/sniper_actions.py`
- **Go implementation**: `server-go/internal/domain/tanks/sniper.go`
- **Go tests**: `server-go/internal/domain/tanks/sniper_parity_test.go`
- **XML reference**: `TankBaseTemplate_table.xml` (`10000101`), `SkillTemplate_table.xml` (`376100`, `376101`, `376151`, `376201`, `376210`, `376301`, `376310`, `376320`, `376330`, `376401`), `BuffTemplate_table.xml` (`376101`-`376107`, `376111`, `376112`, `376121`, `376141`-`376143`, `376202`, `376203`, `376210`, `376301`-`376306`, `376311`-`376313`, `376321`, `376404`, `376410`, `376412`, `376421`)

---

## 1. Function Parity Table

| Python (`SniperActions`) | Go (`SniperBehavior`) | Status | Notes |
|---|---|---|---|
| `__init__` | `newSniperBehavior` | `match` | Initializes `traps` map and catalog |
| `_cooldown(slot, changed)` | `emitCD`, `CooldownPacket`, `HandlesSlot0Cast` | `diff` | `emitCD` incorrectly returned early for any `a.ActiveCaster == self`, dropping `S1579` in `Update`/`Cast` and `S1572` for slot 2 in `endSpecial` |
| `on_spawn` | `OnSpawn` | `match` | Registers deadlines, resets aim/special/combat timers, applies `376101..376107`, conceals, emits slot 0 `changed=true` |
| `_visibility` | `updateVis`, `IsUntargetable` | `match` | `HasBuff(376111) && !BuffTypes[32]` |
| `_conceal` | `conceal` | `match` | Applies `376111` + `376112` and updates visibility |
| `_activity` | `activity` | `match` | Sets `combatEnd = now + 2000`, removes `376111`/`376112`, applies `376121` |
| `on_combat` | (default no-op `OnDamageDealt`/no `OnCombat`) | `match` | Old traps/hits do not reveal stealth |
| `on_damage` | `OnDamage` | `match` | Calls `activity` if `self.Alive && HPLoss > 0` |
| `_reset_aim` | `resetAim` | `diff` | Emitted CD via `emitCD`, which was dropped during `Update` (`a.ActiveCaster == self`) |
| `update` | `Update` | `diff` | `emitCD` on gaining `376142` was dropped; `IsReady` silence scan should check `!b.End.Active` and `b.EffectType` fallback |
| `_speed` | `Speed` | `match` | Returns `0` while `s.ready != nil` |
| `blocked` | `Blocked` | `match` | Returns `true` while `s.ready != nil` |
| `_end_special` | `endSpecial` | `diff` | `emitCD(0, true)` and `emitCD(2, false)` were dropped during `Cast(slot=0, idx=2)` because `a.ActiveCaster == self` |
| `interrupt` | `Interrupt` | `match` | Emits `S1583`, clears `ready`, calls `endSpecial` & clears `untargetable` on death, syncs speed |
| `_mark_hit` | `markHit` | `match` | Consumes own `376410` for `1.0 * power` true damage + `376412`, re-applies `376410`, propagates `lost = lost or hit` |
| `_push` | `HandleFlight` (`376201` branch) | `diff` | Used `PrepareDisplacement` (skips `stop_position` for `kind=0` walk, emits `stop_move` before `Interrupt`) and passed `dir=0` to `SetMotion` causing duplicate `MoveEvent` |
| `_bullet_hit` | `HandleFlight` | `diff` | `376320` splash filtered by `!IsUntargetable` instead of `IsAreaTargetable` |
| `_flight` | `HandleFlight` (`piercingStep`) | `match` | `pierce=false`, `contact_radius=36.0` |
| `clear_hidden_traps` | `ClearHiddenTraps` | `match` | Deterministic sorted trap removal for non-triggered traps within radius |
| `_event('sniper_wall')` | `stepWall` | `diff` | Missing `accept_water_reclip` support (blocked on shared `actor.go`/`thuytinh.go` `water_motion_reclip`) |
| `_event('sniper_special_end')` | queued closure in `Cast` | `match` | Generation-checked (`specialGen`) |
| `_event('sniper_ready')` | queued closures in `Cast` | `diff` | Slot 10 used `AddObject` instead of `AddFriendlyObjectWithType` (leaked invisible mine `S1556` to enemies); `376330` strip filtered by `IsUntargetable` instead of `IsAreaTargetable` |
| `_event('sniper_trap')` | `checkTrap` | `diff` | Slow AoE filtered by `!IsUntargetable` instead of `IsAreaTargetable` |
| `_event('sniper_blast')` | queued closure in `checkTrap` | `diff` | Damage AoE filtered by `!IsUntargetable` instead of `IsAreaTargetable` |
| `cast` | `Cast` | `diff` | `emitCD` dropped `S1579` on `isAimed`, `hasSpecial`, and slot 2 (`Space`) |

---

## 2. Go-vs-Python Findings

### High
1. **`emitCD` drops packets whenever `a.ActiveCaster == self` (`sniper.go:79`)**:
   - `Arena.Step` sets `a.ActiveCaster = actor, a.CurrentSlot = -1` around `actor.Update`, and `executeCast` sets `a.ActiveCaster = t, a.CurrentSlot = req.Slot` around `Behavior.Cast` and only emits `CooldownPacket` (`S1572`) for `req.Slot`.
   - Consequently, `S1579` slot-icon changes (on stationary aim `376151`, aim reset `376100`, Space activation `376310`, Space shot progression `376320`/`376330`, Space end `376100`) AND `S1572` for slot 2 (15s Space cooldown when firing the 3rd Space shot) were all silently dropped.
2. **R mine (`376401`) visibility leak (`sniper.go:509`)**:
   - Python sends `friendly(self, packet)` for `376401` so enemies do not receive `S1556` for the hidden mine. Go called `ar.AddObject(...)`, broadcasting `S1556` to all viewers.

### Medium
3. **E (`376201`) knockback `stop_position` & duplicate `MoveEvent` (`sniper.go:312, 321`)**:
   - `PrepareDisplacement(a, nowMS, true, false)` skipped `PeekStopPosition` for normal `kind=0` walking and emitted `EncodeStopMove` before `Interrupt`.
   - `target.SetMotion(a, start, dest, 720, 0, 1, nowMS)` passed `dir=0`, causing `SetMotion` to emit a `MoveEvent` at `start` in addition to `emitMoveScene` at `dest`. Passing `dir=8` matches Python's single `MoveEvent`.
4. **AoE target filtering uses `IsUntargetable` instead of `IsAreaTargetable` (`sniper.go:352, 411, 556, 568`)**:
   - Python uses `enemies(self, area=True)` (`is_area_targetable()`) for Space shot 2 (`376320`) splash, Space shot 3 (`376330`) strip, mine trigger slow (`376404`), and mine explosion damage (`376402`). Go used `IsUntargetable`, which misses actors with `AreaTargetableWhileUntargetable`.

### Low
5. **`stepWall` missing `accept_water_reclip` (`sniper.go:587-590`)**:
   - Deferred to Phase 3 shared issue (requires `WaterMotionReclip` in `arena/actor.go` and `tanks/thuytinh.go`).
6. **`Update` silence check & `OnSpawn` `combatEnd` (`sniper.go:161, 222-226`)**:
   - Check `!b.End.Active` and fall back to `b.EffectType` in the `s.ready` silence loop; clear `s.combatEnd` on spawn instead of setting `0`; remove dead `skillIDOrZero` helper.

---

## 3. Fixes Applied
Applied in `server-go/internal/domain/tanks/sniper.go` and verified in `server-go/internal/domain/tanks/sniper_parity_test.go`:
1. Updated `emitCD` guard to `if a.ActiveCaster == self && !changed && slot == a.CurrentSlot { return }`, restoring `S1579` slot-icon changes during `Update`/`Cast` and `S1572` slot 2 cooldown emission on `endSpecial`.
2. Switched hidden mine `376401` spawn to `ar.AddFriendlyObjectWithType(arena.ObjectTypeMapObject, 376401, cur.Camp, cur.ID, intPoint(cast.start))`.
3. Replaced `PrepareDisplacement` in E (`376201`) knockback with Python's exact `PositionAt`/`PeekStopPosition`/`Interrupt`/`EncodeStopMove` sequence and passed `dir=8` to `target.SetMotion` so only `emitMoveScene` emits the single `MoveEvent`.
4. Switched `376320` splash, `376330` strip (`areaEnemyTargets`), `sniper_trap` slow (`376404`), and `sniper_blast` damage AoE filtering from `IsUntargetable` to `IsAreaTargetable`.
5. Cleared `s.combatEnd.Clear()` in `OnSpawn`, added `!b.End.Active` and `b.EffectType` fallback in `Update`, cleaned up orphan trap in `checkTrap` if owner missing, and removed dead `skillIDOrZero`.

Verified with `go test -v ./internal/domain/tanks -run "TestSniper|TestGoldenDiffAll81M6Tanks/10000101"`: all 6 tests (`TestGoldenDiffAll81M6Tanks/10000101_SniperActions`, `TestSniperParityCapabilitiesAndCrystalCDR`, `TestSniperParityStationaryAimConcealAndSlot0CDPackets`, `TestSniperParityEKnockbackWallStunSingleMoveAndMark`, `TestSniperParitySpace3ShotsCooldownAndCancel`, `TestSniperParityRMineFriendlyVisibilityAreaAndShiftAll`) PASS.

---

## 4. Shared-File Issues (Deferred to Phase 3)
1. **Water-wall reclip tracking (`server-go/internal/domain/arena/actor.go`, `server-go/internal/domain/tanks/thuytinh.go`)**:
   - Python (`melee_common.py:accept_water_reclip`, `thuytinh_actions.py:193-213`) records `water_motion_reclip` on `target` when ThuyTinh's water wall clips an active `kind=1` forced motion, allowing `SniperActions._event('sniper_wall')` to treat the water wall clip as a wall impact and apply the `376210` stun. Go `TankActor` and `ThuyTinhBehavior` do not yet record `water_motion_reclip`.
2. **`piercingStep` water-wall check when `ThroughWalls == true` (`server-go/internal/domain/tanks/factory.go:421-432`)**:
   - Python `melee_common.py:piercing_step` skips `wall_contact` when `through_walls=True` (and doesn't check `water_rects`), whereas Go `factory.go:piercingStep` still checks `WaterWallRects` even when `proj.ThroughWalls == true`.

---

## 5. Known Python Bugs (ADR-0005)
1. **`_cooldown(2)` / `endSpecial` during `index == 2` (`sniper_actions.py:373-380`)**:
   - `self.special` is ended synchronously on initiating the 3rd Space shot (`index == 2`), starting Space's 15s cooldown immediately at cast windup start rather than after the 100ms windup; if stunned during that 100ms windup, the 3rd shot is cancelled (`S1583`) while Space stays on 15s cooldown. Ported faithfully to Go.
2. **`aim_state['begin']` vs `next_stack_at` on aimed shot (`sniper_actions.py:403`)**:
   - Firing an aimed basic (`376151`) resets `aim_state['begin'] = now` (1500ms to regain `376142`), without resetting `next_stack_at` or `count` for `376141` armor-pen stacks. Ported faithfully to Go.
3. **`clear_hidden_traps` (`sniper_actions.py:235-241`)**:
   - Removes armed trap from `self.traps` and emits `remove_object`, without clearing `s.traps` on Sniper's own death/respawn (`on_spawn` preserves existing traps, and `on_combat` is a no-op so old traps do not reveal Sniper's new life). Ported faithfully to Go.

---

## 6. Skill Description vs Python Discrepancies
1. **Skill Width vs `contact_radius` (`376151`, `376201`, `376310`, `376320`)**:
   - XML `SkillTemplate_table.xml` specifies `iWidth=96` (half-width 48), whereas Python `piercing_step` uses `contact_radius=36` (only `376330` uses `in_strip(..., 48)` matching `iSRangeParam=48`).
2. **Space Buff `376306` description vs XML/code**:
   - XML `376306` `szBuffDesc` states "攻击速度降低50%", while its XML `fEffectValA=1, nTypeParam=10` increases attack-speed stat by `+100%`; in practice Python ignores attack speed during Space by hardcoding `cooldowns[0] = now + 1250` (`1.25s`).
3. **Passive Penetration `376141` (`nTypeParam=8`)**:
   - XML description says "每0.5秒增加10%的物理穿透，最多叠加10层" (and starts stacking at `next_stack_at = begin + 2000`, i.e., 0.5s after entering aimed form at 1.5s), multiplying `iCentesis` flat penetration by `(1 + 0.1 * stacks)` via `nTypeParam=8` rather than adding % armor penetration (`nTypeParam=34`).
4. **"Cannot damage buildings" (`无法对建筑造成伤害`)**:
   - XML descriptions for `376301` and `376401` state they cannot damage buildings; Python `sniper_actions.py` does not explicitly filter `map_object` in `enemies()`, relying on map/arena damage immunity rules if applicable.
5. **Aimed Basic `376151` visual debuff (`376321`)**:
   - Python applies `376321` (400ms visual buff) on `376151` basic hit, not mentioned in `376401` XML description.
