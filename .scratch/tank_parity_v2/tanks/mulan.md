# Mulan (`10000099`, `MulanActions` / `MulanBehavior`) — 3-Way Logic Parity Report

- **Tank**: `mulan` (`key=tank_mulan`, `tank_id=10000099`, Hoa Mộc Lan)
- **Python Oracle**: `server/domain/actions/mulan_actions.py` (plus `server/domain/battle/tank_actions.py`, `server/domain/battle/melee_common.py`, `server/domain/bots/bot_ai05.py`)
- **Go Implementation**: `server-go/internal/domain/tanks/mulan.go`
- **Go Tests**: `server-go/internal/domain/tanks/mulan_parity_test.go`

---

## 1. Function Parity Table

| Python (`MulanActions`) | Go (`MulanBehavior`) | Status | Notes |
|---|---|---|---|
| `SLOTS`, `MARKS`, `E_BUFFS`, `CHARGE_BUFFS` | `mulanSlots`, `mulanMarks`, `mulanEBuffs`, `mulanChargeBuffs` | `match` | Exact template IDs and slot mapping (`0, 1, 2, 10`). |
| `__init__` | `NewMulanBehavior` | `match` | `ready`, `dash`, `fields`, `rWindow` initialized cleanly. |
| `_cooldown` | `CooldownPacket` / `emitCD` | `diff` | `emitCD` passed raw `endMS` to `emitCooldownSlot` without `max64(0, endMS)` clamp; fixed to match `CooldownPacket`. |
| `on_spawn` | `OnSpawn` | `match` | Registers `rWindow` deadline, resets `ready`/`dash`/`rWindow`, syncs slots, applies `374101` & `374102`, emits `S1579` for slots 2 & 10. |
| `_speed` | `SpeedOverride` | `match` | Returns `0, true` when `t.ready != nil`. |
| `blocked` | `Blocked` | `match` | Blocks when `t.ready != nil \|\| t.dash != nil` (preserving `skill:2` guard). |
| `cc_immune` | `CCImmune` | `match` | Immune (including slows) when `t.ready != nil \|\| t.dash != nil \|\| HasBuff(374125) \|\| HasBuff(374414)`. |
| `_mark` | `mark` | `match` | Rejects `EffectType: 49`, tracks caster's mark `374111..374114`, on 5th hit deals `0.08 * target.MaxHP` physical, applies `374122`, `374123`/`374124` (`2000ms`), `374125`/`374126`. |
| `_hit` | `hit` | `match` | Applies `Damage`, triggers `mark` if `HPLoss > 0 && self.Alive && self.Generation == gen`. |
| `_flight` | `HandleFlight` | `match` | Non-piercing `piercingStep` (`374100`) calling `hit` (`basic=true`). |
| `_end_dash` | `endDash` | `match` | Clears `dash`, settles `Position`, clears `Motion` & `ForcedUntil`, removes `mulanEBuffs` + `374431`. |
| `_clear_charge` | `clearCharge` | `match` | Removes `mulanChargeBuffs`, emits `emitCD(2, true)`, calls `SyncSpeed`. |
| `interrupt` | `Interrupt` | `match` | No-op if `self.Alive`; on death clears `ready`, `rWindow`, calls `endDash`, `clearCharge`, `emitCD(10, true)`. |
| `update` | `Update` | `match` | Clears expired `rWindow` and emits `emitCD(10, true)`. |
| `_move_target` | `moveTarget` | `diff` | **Bug**: passed `dir=0` to `tgt.SetMotion`, causing `SetMotion` to emit an extra bogus `MoveEvent` (`Start`, `Direction: 0`) before `emitMoveScene` (`Dest`, `Direction: 8`). Fixed to `dir=8`. |
| `_swing` | `swing` | `match` | Per-swing hit dedup, `1.27`/`1.59`/`1.98` multipliers, `374213`, and on `idx == 2` adds `0.03 * target.MaxHP` true damage + `374233`. |
| `_release` | `release` | `match` | Charge fraction `0..1` over `3000ms`, strip `120+360*frac` x `300`, `2.23*(1+frac)*power`, `EncodeInterrupt(374301)`, `SkillEvent`, `374213`, `120px` knockback at `360px/s`. |
| `_event('mulan_swing')` | `Cast` inline `a.Queue(nowMS+650*idx, ...)` | `match` | Applies `374222`/`374232`, hits enemies within `144px`, pulls toward `Motion.Dest` at `240px/s`. |
| `_event('mulan_dash')` | `stepDash` | `diff` | **Bug**: `cur.SetMotion` for R2 second 168-unit thrust passed `dir=0` instead of `dir=8`, emitting a duplicate `MoveEvent`. Fixed to `dir=8`. |
| `_event('mulan_sword_land')` | `Cast` inline `a.Queue(nowMS+500, ...)` | `match` | Replaces `374401` with `374402`, deals `1.34 * power` within `144px`, applies `374404` (`2000ms`) & `374405`, activates `rWindow` + `374406` + `emitCD(10, true)`. |
| `_event('mulan_field')` | `stepField` | `match` | 250ms ticks applying/refreshing `374422` (`min(550, end-now)`) + 1000ms `0.67 * power` periodic damage; cleans up at `end`. Simplified stack lookup via `BuffByTemplate`. |
| `cast` | `Cast` | `diff` | **Bug**: `self.SetMotion` for E (`slot=1`) and R2 (`slot=10`) passed `dir=0` instead of `dir=8`, emitting a duplicate `MoveEvent` (`Start`, `Direction: 0`). Fixed to `dir=8`. |

---

## 2. Go-vs-Python Findings

### Medium
1. **Duplicate `MoveEvent` emitted on `SetMotion` (`dir=0`) and missing `Direction: 8` via `emitMoveScene` across E dash, R2 dash, R2 secondary thrust, and `moveTarget`** (`server-go/internal/domain/tanks/mulan.go:220-224, 324-330, 489-550`):
   - In Python `TankActions._set_motion` + `combat_protocol.move_event`, setting motion does **not** emit a `MoveEvent`; `mulan_actions.py` emits a single `MoveEvent` with `dest`, `direction=8`, `kind=1` or `kind=3`.
   - In Go `TankActor.SetMotion`, passing `dir != 8` (`dir = 0`) automatically appends a `MoveEvent` with `Start` and `Direction: 0`, and `mulan.go` then also called `kit_helpers.go:emitMoveScene` which left `Direction: 0` instead of `Direction: 8`. Fixed `SetMotion` to `dir=8` and replaced `emitMoveScene` calls in `mulan.go` with local `mulanEmitMove` setting `Direction: 8`.

### Low
2. **Negative `endMS` safety in `emitCD` and unnecessary slice allocation in `stepField`** (`server-go/internal/domain/tanks/mulan.go:99-110, 357-363`):
   - `CooldownPacket` clamps `max64(0, endMS)` while `emitCD` passed `endMS` directly.
   - `stepField` iterated `tgt.Buffs.Values()` (allocating a slice) instead of `tgt.BuffByTemplate(374422, dueMS)`.

---

## 3. Fixes Applied
- `server-go/internal/domain/tanks/mulan.go`:
  1. Changed `dir` argument in `SetMotion` calls from `0` to `8` in `moveTarget`, `stepDash` (R2 168-unit thrust), and `Cast` (E and R2 initial dash) so `SetMotion` does not emit an extra `Direction: 0` event.
  2. Added local `mulanEmitMove` helper setting `Direction: 8` (matching Python `combat_protocol.move_event`) instead of `kit_helpers.go:emitMoveScene` (which leaves `Direction: 0`).
  3. Clamped `max64(0, endMS)` in `emitCD`.
  4. Replaced `tgt.Buffs.Values()` loop in `stepField` with `tgt.BuffByTemplate(374422, dueMS)`.
- `server-go/internal/domain/tanks/mulan_parity_test.go`:
  - Added full end-to-end lifecycle & `ShiftAll` tests covering E 3-swing dash + 5-hit passive mark + single `MoveEvent` check, Space charge/recast/`ShiftAll`/auto-release, R1 sword drop/field/R2 target priority/2-stage thrust, and death/interrupt cleanup.
  - Captured packets returned directly by `ar.HandleInput(...)` rather than calling `ar.FlushPackets()` afterwards (since `HandleInput` already flushes).

---

## 4. Shared-File Issues (Deferred to Phase 3)
1. `server-go/internal/domain/tanks/kit_helpers.go:52-60`: `emitMoveScene` leaves `MoveEvent.Direction` as `0` instead of `8` (Python `combat_protocol.move_event` always packs `8`).
2. `server-go/internal/domain/bots/profiles.go:337-338`: Mulan recast check tests `actor.HasBuff(374401, nowMS)` (374401 is the falling-sword map object template, not buff `374406` / `rWindow`) and unconditionally returns `true` for `slot == 2` instead of checking `IsReady()` (compare Python `server/domain/bots/bot_ai05.py:53-54`).
3. `server-go/internal/domain/arena/actor.go:3543`: `executeCast` emits `CooldownPacket` (`S1572`) whenever `Behavior.Cast` returns `true` and emits packets/scene updates, which produces an extra `S1572` alongside `S1579` on `ID == 1` slot 2 charge/release compared to Python `mulan_actions.py`.

---

## 5. Known Python Bugs (ADR-0005)
None identified inside `mulan_actions.py` itself (its hardcoded deviations from XML descriptions below are ported faithfully to Go).

---

## 6. Skill Description vs Python Discrepancies
1. **Passive `[374101]` vs `[374401]` & `BuffTemplate_table.xml` (`374123`, `374124`, `374125`, `374126`)**:
   - `[374101]` XML desc states 2s slow ("持续2秒"), `[374401]` XML desc states 3s slow ("在3秒内"), and `BuffTemplate_table.xml` `374123`/`374124` have `iPersistTime=3000`. Python explicitly overrides `duration=2000`; Go matches Python.
   - `[374401]` XML desc states 1s 巾帼英雄 duration on 5th-stack trigger ("持续1秒"), while `BuffTemplate_table.xml` `374125`/`374126` have `iPersistTime=1250`. Python uses default XML `1250ms`; Go matches Python.
   - `[374401]` XML desc states basic attacks cannot gain rapid fire or spread shot ("普通攻击无法获得连射和散射效果"); neither Python `mulan_actions.py` nor Go `mulan.go` adds special suppression beyond shared `shoot()`/`map_objects`.
2. **E `[374201]` 落英三式**:
   - XML desc states each sweep deals +25% more than the previous (`1.27`, `1.5875`, `1.984375`), while Python hardcodes `(D('1.27'), D('1.59'), D('1.98'))`. Go matches Python.
3. **Space `[374301]` 连城斩**:
   - XML desc states "无法对建筑造成伤害" ("cannot damage buildings") and `iWidth=120`. Python uses `in_strip` with width `300` and `enemies(self, area=True)` without excluding `map_object`. Go matches Python.
4. **R `[374401]` / `[374411]` 裂空斩 / 破穹斩**:
   - XML desc states "无法对建筑造成伤害" ("cannot damage buildings") and `374404` `BuffTemplate_table.xml` has `iPersistTime=1500` while XML desc states 2s ("持续2秒"). Python does not exclude `map_object` in `enemies()`, and explicitly sets `duration=2000` for `374404`. Go matches Python.
