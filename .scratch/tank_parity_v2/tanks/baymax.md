# Tank Parity Review: Baymax (`10000073`)

- **Tank**: `baymax` (`key=tank_baymax`, `tank_id=10000073`, `class=BaymaxActions`)
- **Python Oracle**: `server/domain/actions/baymax_actions.py`
- **Go Implementation**: `server-go/internal/domain/tanks/baymax.go`
- **Go Tests**: `server-go/internal/domain/tanks/baymax_parity_test.go`

---

## Function Parity Table

| Python (`baymax_actions.py`) | Go (`baymax.go`) | Status | Notes |
|---|---|---|---|
| `SLOTS`, `__init__` | `baymaxSlots`, `NewBaymaxBehavior`, `BaymaxBehavior` | `match` | `eCount=3`, `ready/dash/link/form=nil`, `ShiftDeadlines` shifts `eNextCharge`, `passiveReadyAt`, `dash.previous`, `form.end` |
| `_resource` | `resource`, `AddResource` | `match` | Checks `InStasis(nowMS)`, clamps `[0, iMp]`, emits `scene.MP` on change |
| `_cooldown` | `CooldownPacket`, `emitCD` | `match` | Handles slot 1 (`eCount`, `eNextCharge`) and slot 10 (`347421` while `link != nil`) |
| `_link_slot` | `emitLinkSlot` | `match` | Emits `S1579` when `self.ID == 1` + `S1572` |
| `on_spawn` | `OnSpawn` | `match` | Sets `MP`, clears active state, applies `347101`, re-applies `347103` remaining duration, schedules `stepMP`, emits link slot |
| `_emergency` | `emergency`, `EmergencyCheck` | `match` | Excludes `IsMapObject`, checks `HP <= 0.3*MaxHP` and `Dist <= 360`, picks min `(HP/MaxHP, ID)`, 30s CD, applies `347103`/`347102`/`347104`, heals `4.5*iAttack` |
| `_valid_link` | `validLink` | `match` | Checks `alive`, `MP > 0`, target `alive`/`generation`/`347401` version, `Dist <= 360` |
| `_end_link` | `endLink`, `endLinkWithCD` | `match` | Clears `link`, removes `347402` and `347401` (version-matched), syncs & emits slot 10 |
| `_clear_guard` | `clearGuard` | `match` | Removes `347303` on target if `BuffVersion == guardVersion` |
| `interrupt` | `Interrupt` | `match` | Stops dash (`StopPosition`, `ForcedUntil.Clear`, `MoveEvent(0,5)`), clears guard & `347302`, emits `S1583(347301)`; on death ends link and clears `form` |
| `on_target_death` | `OnTargetDeath` | `match` | Ends link if target matches; interrupts `ready`/`dash` if target matches |
| `_speed` | `SpeedOverride` | `match` | Returns `(0, true)` when `t.ready != nil` |
| `blocked` | `Blocked`, `superBlocked` | `match` | Blocks all actions during `ready`/`dash` while letting `bay_ready`/`stepDash` check `superBlocked` |
| `update` | `Update` | `match` | Interrupts on seal/lost-motion, validates link, recharges E charges, runs `emergency` |
| `_push` | `pushTarget` | `match` | Checks `Alive`/`CCImmune`, `PeekStopPosition`, interrupts target, emits `S1554` if stopped, `SetMotion(..., dir=8, kind=1)` + `MoveEvent` |
| `_arrive` | `arrive` | `match` | Clears `dash`/`347303`/`347302`, grants `347321`/`347331` shields (`0.5*maxHP`), applies `347322`, pushes enemies `<= 216`, enters 10s `form` (`347324..347327`), schedules `stepForm` |
| `_flight` (`347201`) | `HandleFlight` | `match` | Spawns & expires `347201` map object, deals `2*power` AoE (`<= 120`), pushes `120px`, applies `347213`, triggers `347214` + 5x`+5` MP ticks |
| `_event` (`bay_mp`, `bay_refund`, `bay_link`, `bay_ready`, `bay_dash`, `bay_form`) | `stepMP`, `HandleFlight` closures, `stepLink`, `Cast` (`bay_ready`), `stepDash`, `stepForm` | `match` | Same-tick ordering, generation/pointer checks, `ActorContact` dash hits (`2.66*power` + `347312`), 500ms form pulses (`0.5*power` + 72px push) |
| `cast` | `Cast` | `diff` | Slot 10 tether cancel (`baymax.go:565`) can emit a duplicate `S1572` for `self.ID != 1` if `347402` is absent while `347401` exists |
| (Go adapters) | `HandlesSlot0Cast`, `IsReady`, `SetBorrowedMode`, `ShiftDeadlines`, `ReduceENextCharge` | `match` | Required for `TankActor`, `ShiftAll`, Guild 3300, and Kakashi borrowed E isolation |

---

## Go-vs-Python Findings

### Medium

1. **Duplicate `S1572` on slot 10 tether cancel when `self.ID != 1` (`server-go/internal/domain/tanks/baymax.go:565`)**:
   - In `Cast`:
     ```go
     emitS1572 := !inExecuteCast || (self.ID != 1 && !self.HasBuff(347402, nowMS))
     ```
   - When `inExecuteCast == true` and `self.ID != 1` (e.g., player 2 or bot Baymax cancelling tether via `C503`), if `347402` is missing while `347401` is still on the ally, `emitS1572` becomes `true`, so `endLinkWithCD` emits `S1572`, `removeBuffIDs(tgt, 347401)` emits `S1559`, and then `TankActor.executeCast` (`actor.go:3543`) emits a **second** `S1572(347401)`.
   - Python (`baymax_actions.py:352-353` -> `_end_link` -> `_link_slot`) emits exactly one `S1572` for `self.id != 1`.
   - Fix: set `emitS1572 := !inExecuteCast`.

---

## Fixes Applied

- Updated `server-go/internal/domain/tanks/baymax.go` line 565 from `emitS1572 := !inExecuteCast || (self.ID != 1 && !self.HasBuff(347402, nowMS))` to `emitS1572 := !inExecuteCast`.
- Added regression coverage in `server-go/internal/domain/tanks/baymax_parity_test.go` for:
  - Non-ID-1 (`ID != 1`) Baymax tether cancel via `C503` emitting exactly 1 `S1572(347401)` (even if `347402` was missing).
  - Tether auto-breaking when distance exceeds `360` or MP drops below `10` on tick.
  - E bomb (`347201`) missing all enemies granting no `347214` / MP refund, and 2nd E bomb replacing `347214` version to cancel stale ticks from the 1st bomb.

---

## Shared-File Issues (Deferred to Phase 3)

1. **`server-go/internal/domain/bots/profiles_ai01_20.go`**: Baymax (`10000073`) bot AI does not implement Python `bot_ai02.py`'s `actor.link` tether-cancel (`bot_ai02.py:71-74`), `actor.form` desired-range (`bot_ai02.py:38`), or `actor.link` goal-following (`bot_ai02.py:252-258`).
2. **`server-go/internal/domain/arena/actor.go:701-703`**: `TankActor.AddMP` only checks `t.NoelBoxID != 0` instead of `t.InStasis(nowMS)` (does not affect `BaymaxBehavior`, which uses its own `resource` helper checking `self.InStasis(nowMS)`).

---

## Known Python Bugs (ADR-0005)

1. **`_link_slot` local-button gate (`baymax_actions.py:40`)**: `S1579` (`changed=True`) is gated on `self.id == 1` instead of `human(self)` / local player. Ported faithfully in Go (`baymax.go:180, 323, 726`).
2. **AoE / dash target loops omit `is_area_targetable()` (`baymax_actions.py:179-184, 204-208, 305-311, 334-339`)**: Loops check `alive` and `camp != self.camp` without `is_area_targetable()`, allowing hits on stealthed (`358902`) enemies. Ported faithfully in Go.

---

## Skill Description vs Python Discrepancies

1. **`[347101]` 生命扫描**: XML `szDesc` only describes the `450%` emergency heal (`HP <= 30%`) and omits the `2s` `50%` damage-reduction buff (`347104`) and `+5 MP/s` regen (both are described in `[347401]`'s passive tooltip and implemented in Python/Go).
2. **`[347201]` 超能炸弹**: XML has `iSelectRange=96`, whereas Python (`baymax_actions.py:207`) and Go (`baymax.go:519`) use explosion hit radius `120`.
3. **`[347301]` 超能战士**: XML `szDesc` states Baymax "enters flight state" (`进入飞行状态`) with `+100%` base move speed, whereas Python/Go apply `347324..347327` (`+100%` speed and basic-attack silence) without wall/water-crossing flight.
4. **`[347401]` 超能治愈 & `[347411]` 治疗链**: XML `[347401]` `szDesc2` contains an unrelated copy-pasted dash tooltip ("冲刺固定距离..."); XML `[347411]` has `iMpCost=5` whereas `[347401]` `szDesc`, Python, and Go consume `10` MP/sec during the tether.
