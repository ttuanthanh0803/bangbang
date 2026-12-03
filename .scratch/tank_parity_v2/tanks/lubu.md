# Tank Parity Report: `lubu` (10000075 / `LuBuActions`)

- **Python Oracle**: `server/domain/actions/lubu_actions.py` (`LuBuActions`)
- **Go Implementation**: `server-go/internal/domain/tanks/lubu.go` (`LuBuBehavior`)
- **Go Tests**: `server-go/internal/domain/tanks/lubu_parity_test.go`
- **Tank ID**: `10000075` (`nBullet=349100`, `nSkill1=349201`, `nSkill2=349301`, `nSkill3=349101`, `nSkill4=349401`)

---

## Function Parity Table

| Python (`LuBuActions`) | Go (`LuBuBehavior`) | Status | Notes |
|---|---|---|---|
| `__init__` | `NewLuBuBehavior` / `LuBuBehavior` | `diff` | Missing `borrowed` flag (`SetBorrowedMode` / `BorrowableBehavior`) and `suppressCastCD` flag for exact CD ordering. |
| `_resource` | `resource` + `AddResource` | `diff` | Missing `AddResource` (`arena.ResourceProvider`); used `self.InStasis(nowMS)` instead of `self.NoelBoxID != 0` (`noel_box`); missing borrowed-mode delegation. |
| `_cooldown` | `CooldownPacket` / `emitCD` | `diff` | `Cast` skipped `emitCD` when `a.ActiveCaster == self`, letting `executeCast` emit `S1572` after `Cast` with wrong skill ID (`349100`/`349201` instead of `349121`/`349211`) and wrong order. |
| `on_spawn` | `OnSpawn` | `diff` | Should guard `t.borrowed` and reset `t.ready = nil`; `syncCooldownSlots` iterated map `lubuSlots` in random order. |
| `_empower` | `empower` | `diff` | Must be suppressed when `t.borrowed == true` (`borrowed_e_rules.py` disables `_empower`). |
| `remove_buff` | `RemoveBuff` | `match` | Removes `349113`/`349114` and emits slot 0 CD on `349111`; emits slot 1 CD on `349204` (`emitCD` skips when `t.borrowed`). |
| `_speed` | `SpeedOverride` | `match` | Returns `(0, true)` when `t.ready != nil`. |
| `_stop_packets` | *(missing)* | `missing-in-go` | Go emitted `S1554 StopMove` twice and before `S1564 (ready=1)` instead of `[non-1560, non-stop] + [stop] + [1560]`. |
| `blocked` | `Blocked` | `match` | Returns `true` when `t.ready != nil` or `BaseBehavior.Blocked`. |
| `cc_immune` | `CCImmune` | `match` | Returns `true` when `t.ready != nil && t.ready.slot == 2`. |
| `reject_buff` | `RejectBuff` | `match` | Rejects enemy buffs when `t.ready != nil && t.ready.slot == 2`. |
| *(via `info['untargetable']`)* | `IsUntargetable` | `match` | Returns `true` when `t.ready != nil && t.ready.slot == 2` (`IsAreaTargetable` inherits this via `TankActor`). |
| *(via `info['damage_immune']`)* | `DamageImmune` | `match` | Returns `true` when `t.ready != nil && t.ready.slot == 2`. |
| `interrupt` | `Interrupt` | `match` | Clears `t.ready`, removes Space object (`destroyed=false`), emits `S1583`, calls `SyncSpeed`. |
| `update` | `Update` | `match` | Interrupts non-Space ready windup if slot 1 is sealed (`SkillSealed(a, 1, nowMS)`). |
| `_r_hit` | `HandleFlight` (`349401` callback) | `match` | Deals `1.84 * power` physical damage, applies `349402`, grants `+20` MP if alive and same generation. |
| `_flight` | `HandleFlight` | `diff` | Basic attack (`349100`/`349121`) only checked `a.CheckAbsorbed` inside `best != nil`, and omitted `a.WaterWallRects(nowMS)` check. |
| `_event('lubu_regen')` | `stepRegen` | `match` | Re-queues every 5000ms while alive & matching generation; grants `+10` MP. |
| `_event('lubu_arrive')` | `Cast` arrival timer | `diff` | Missing `cur.Generation != cast.generation` / `ar.Finished()` guard; `emitCD` on `349204` must skip when `t.borrowed`. |
| `cast` | `Cast` | `diff` | `t.ready = cast` was set *after* `applyBuffIDs(..., 349302)` so `SyncSpeed` saw `t.ready == nil`; CD emission order/ID wrong; missing `_stop_packets` ordering. |
| *(none)* | `HandlesSlot0Cast` / `IsReady` | `extra-in-go` | Required Go `arena.TankBehavior` / `TankActor` hooks (`HandlesSlot0Cast() == true`, `IsReady() == (t.ready != nil)`). |
| *(none)* | `SetBorrowedMode` | `missing-in-go` | Required `arena.BorrowableBehavior` hook for Kakashi borrowed E (`10000075: DisabledPassives: ["_empower"]`). |

---

## Go-vs-Python Findings

### High
1. **Missing `arena.ResourceProvider` (`AddResource`) & wrong stasis check in `resource()`**:
   - `LuBuBehavior` did not implement `AddResource(a *arena.Arena, self *arena.TankActor, delta int, nowMS int64)`, preventing external MP grants/drains (Medusa, Doraemon, Athena) from affecting LuBu.
   - `resource()` checked `self.InStasis(nowMS)` instead of `self.NoelBoxID != 0` (Python `lubu_actions.py:28` only checks `getattr(self, 'noel_box', None)`).
2. **`HandleFlight` (`349100`/`349121`) missing pre-contact `CheckAbsorbed` and `WaterWallRects`**:
   - `a.CheckAbsorbed` was only invoked inside `if best != nil && (!hasWall || bestF < wallFrac)`. Aquaman's 96px absorb radius and Zoro/ChuDu reflection could be missed when no 36px tank contact occurred.
   - `a.WaterWallRects(nowMS)` was never checked, allowing LuBu basic shots to pierce ThuyTinh water walls instead of expiring (`ExpiredBullets`) as Python `_water_blocked_flight` does.
3. **Missing `arena.BorrowableBehavior` (`SetBorrowedMode`)**:
   - `borrowed_e_rules.go` specifies `10000075: {DisabledPassives: []string{"_empower"}}`. Without `SetBorrowedMode`, Kakashi borrowing LuBu's E would trigger `empower` (granting shield `349112` and enhanced basic buffs `349111`/`349113`/`349114`), emit LuBu's slot cooldown packets over Kakashi's E slot, and bypass host `ResourceProvider` MP handling.
4. **`Cast` set `t.ready = cast` *after* `applyBuffIDs(349302)`**:
   - In `lubu.go:389-393`, `applyBuffIDs(a, self, self, nowMS, 349302)` ran before `t.ready = cast`, causing `SyncSpeed` inside `ApplyBuff(349302)` to see `t.ready == nil` (non-zero speed) instead of `0`.

### Medium
5. **Wrong `S1572` cooldown skill ID and packet order in `Cast`**:
   - `lubu.go:321` skipped `t.emitCD(a, self, slot, false, nowMS)` when `a.ActiveCaster == self`, letting `TankActor.executeCast` emit `CooldownPacket` after `Cast` returned. For enhanced basic (`349111` removed during `Cast`) and E2 (`349204` removed during `Cast`), `executeCast` emitted `349100`/`349201` after `S1559`/`S1579` instead of `349121`/`349211` before `remove_buff`. For E1/Space/R, `S1572` was emitted after `_empower`/`Shoot`/`ready=1`.
6. **Missing `_stop_packets` packet ordering & duplicate `S1554 StopMove` in `Cast` (slot 1 / 2)**:
   - `lubu.go:438-440` emitted `EncodeStopMove` before `SyncSpeed` (which also emits `EncodeStopMove`) and queued `ready=1` in `a.scene` (which flushed after `a.packets`), putting `S1554`/`S1560` before `S1564 (ready=1)` instead of Python's `[non-1560, non-stop] + [stop] + [1560]`.

### Low
7. **Non-deterministic map iteration & missing generation/finished checks**:
   - `syncCooldownSlots` iterated `range lubuSlots` (Go map order) instead of `[]int{0, 1, 2, 10}`.
   - `lubu_arrive` callback omitted `cur.Generation != cast.generation` / `ar.Finished()` check, and `OnSpawn` did not reset `t.ready = nil` and `t.suppressCastCD = false`.

---

## Fixes Applied
*(To be applied in `server-go/internal/domain/tanks/lubu.go` and verified in `server-go/internal/domain/tanks/lubu_parity_test.go`)*
1. Implement `AddResource(a *arena.Arena, self *arena.TankActor, delta int, nowMS int64)` (`arena.ResourceProvider`), and change `resource()` stasis guard to `self.NoelBoxID != 0` (plus borrowed-mode delegation to host `ResourceProvider` / `AddMP` when `!self.Alive` checked).
2. Implement `SetBorrowedMode(borrowed bool)` (`arena.BorrowableBehavior`): suppress `OnSpawn`, `empower`, and `emitCD` when `borrowed == true`, while keeping `CooldownPacket` returning `349211` (`end=0`) for slot 1 when `349204` is active so Kakashi inspects the recast skill ID properly.
3. In `HandleFlight` (`349100`/`349121`), run `a.CheckAbsorbed(...)` before contact/wall checks, add `a.WaterWallRects(nowMS)` checks (`ExpiredBullets` when stopped by water wall), and update `proj.Pos = end`.
4. In `Cast`, emit `t.emitCD(a, self, slot, false, nowMS)` at the Python position and set `t.suppressCastCD = true` so `CooldownPacket` returns `nil` for the trailing `executeCast` call.
5. In `Cast` (slot 1 / 2), assign `t.ready = cast` *before* `if slot == 2` (`AddObject` + `349302`), and add `reorderStopPackets` matching Python `_stop_packets` (`[non-1560, non-stop] + [stop] + [1560]`).
6. Iterate `[]int{0, 1, 2, 10}` deterministically in `syncCooldownSlots`, reset `t.ready = nil` / `t.suppressCastCD = false` in `OnSpawn`, and add `cur.Generation != cast.generation || ar.Finished()` guard in `lubu_arrive`.

---

## Shared-File Issues (Deferred to Phase 3)
1. **`server-go/internal/domain/tanks/kakashi.go`**: When Kakashi borrows an E skill that schedules a delayed `ready` callback (such as LuBu E's 50ms `lubu_arrive`), `kakashi.go` only tracks `flightPen`/`flightMult` for `FlightProjectile`s and only holds `inBorrowRun` synchronously around `sess.donor.Cast(...)`, whereas Python `borrowed_e.py` injects `kakashi_pen` and `kakashi_multiplier` into `_queue` / `_event` so delayed `lubu_arrive` damage also receives Kakashi's E damage multiplier and pen.

---

## Known Python Bugs (ADR-0005)
None identified in `server/domain/actions/lubu_actions.py` beyond the XML skill description discrepancies below (which are faithful to the Python oracle).

---

## Skill Description vs Python Discrepancies
1. **Structure Damage Reduction (`349101` / `349121`, `349201`, `349211`, `349401`)**:
   - XML `349101` states: *"Bạo kích gây lên công trình giảm 50% sát thương"* (Enhanced basic / crit deals 50% reduced damage to structures).
   - XML `349201`, `349211`, and `349401` state: *"对建筑造成的伤害降低75%"* / *"Sát thương lên công trình giảm 75%"* (75% reduced damage to structures).
   - Python (`lubu_actions.py` / `tank_actions.py`) does **not** apply any structure-specific damage multiplier/reduction for these skills. Go matches Python faithfully.
2. **Space (`349301`) `iReadyTime` vs `szDesc` / `349302`**:
   - XML `SkillTemplate` `349301` has `iReadyTime="100"`, while `szDesc` says *"蓄力1秒"* (1s charge) and `BuffTemplate` `349302` has `iPersistTime="1000"`. Python uses `1000ms`. Go matches Python.
3. **R (`349401`) `iWidth` vs `piercing_step` `contact_radius`**:
   - XML `349401` has `iWidth="120"`, while Python `piercing_step` uses default `contact_radius=36` (same as `349121` having `iWidth="96"` while basic flight uses `actor_contact` default radius `36`). Go uses `geometry.TankContactRadius` (`36`), matching Python.
4. **Enhanced Basic (`349121`) damage vs `349113` crit**:
   - XML `349101` / `349121` describes the empowered attack as a x2 critical strike (`349113` `nEffectType=31`), whereas Python implements it by passing `raw = power * 2` directly without setting `critical=True` / `critical_display=True` (so `S1605` fury flag is only set if crystal crit attr `27` procs). Go matches Python.
