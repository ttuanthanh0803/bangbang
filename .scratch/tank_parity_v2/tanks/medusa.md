# Tank Parity Review: medusa (`10000058` / `MedusaActions`)

- **Python oracle**: `server/domain/actions/medusa_actions.py`
- **Go implementation**: `server-go/internal/domain/tanks/medusa.go`
- **Go parity tests**: `server-go/internal/domain/tanks/medusa_parity_test.go`
- **Cross-references checked**: `server/domain/battle/tank_actions.py`, `server/domain/battle/battle_runtime.py`, `server/domain/battle/melee_common.py`, `server/domain/battle/borrowed_e_rules.py`, `server/domain/actions/naruto_actions.py`, `server/domain/bots/bot_ai07.py`, `server-go/internal/domain/arena/actor.go`, `server-go/internal/domain/tanks/factory.go`, `server-go/internal/domain/tanks/kakashi.go`, `server-go/internal/domain/tanks/borrowed_e_rules.go`, `server-go/internal/domain/tanks/pea.go`

## Function Parity Table

| Python (`MedusaActions`) | Go (`MedusaBehavior`) | Status | Notes |
|---|---|---|---|
| `__init__` | `newMedusaBehavior` | match | `eCount: 2`, `eNextCharge` inactive, `ready: nil`, `channel: nil` |
| `_resource(delta)` | `AddResource` / `addMP` | diff | Go lacked `arena.ResourceProvider` (`AddResource`) and used `InStasis` instead of `NoelBoxID != 0` |
| `_cooldown(slot)` | `CooldownPacket` / `emitCD` | diff | Missing `borrowed` isolation guard in `emitCD` / `CooldownPacket` / `syncECharge` |
| `on_spawn(now)` | `OnSpawn` | match | Registers `&m.eNextCharge`, sets `MaxMP`/`MP`, applies `333101`/`333102`, emits `MP`, queues `3000ms` regen |
| `_speed(now)` | `SpeedOverride` | match | Returns `0, true` when `m.ready != nil` |
| `blocked(action, now)` | `Blocked` | match | Returns `true` when `m.ready != nil` |
| `_end_channel(now)` | `endChannel` | match | Clears `channel`, sets slot 2 CD (`15000ms` w/ CDR), removes `333302..333305`, caps `333301` to `<= 500ms`, emits CD & syncs speed |
| `interrupt(now)` | `Interrupt` | match | Calls `endChannel`, clears `ready` + emits `S1583` (`333401`), syncs speed |
| `update(now)` | `Update` | diff | Missing `IsChanneling() bool` helper for `actor.IsChannelingOrReady()`; `m.cat` nil fallback |
| `_silence_row(template)` | inline in `Update` | match | Checks `nEffectType in (35, 66)` and `fEffectValB == 0 || (fEffectValB & 4) != 0` |
| `_curse(target, now)` | `curse` | diff | `RejectBuff` spec omitted `SourceID: self.ID` |
| `_drain_mp(target, amount, now)` | `drainMP` (inline) | diff | `target.MaxMP > 0` check wrongly skipped `ResourceProvider.AddResource` when target didn't populate `MaxMP` |
| `on_bullet_hit(flight, target, now)` | `OnBulletHit` | diff | Missing `!m.borrowed` guard around `curse` and `emitCD`/`syncECharge` for Kakashi borrowed E; dead `mult` var |
| `_flight(flight, now)` | `HandleFlight` | match | `333311` delegates to `piercingStep` (`0.75**cnt` decay, curse); others sync `SourceGeneration` from `ctx.generation` |
| `_event` (`medusa_regen`) | `queueRegen` | match | Checks `Alive` and `Generation`, re-queues `+3000ms`, grants `+10` MP |
| `_event` (`medusa_channel`) | `queueChannel` | match | Checks `m.channel == ch && Alive`, ends if `MP < 25`, drains `25` MP, refreshes `333301` `500ms`, shoots 3 `333311` at `-15/0/+15` deg |
| `_event` (`medusa_gaze`) | inline closure in `Cast(10)` | match | Cone `480` radius, `60` deg (`±30`), hits stealthed targets, deals `1.87*power` energy dmg, applies `333402` + `curse` |
| `handle(514, payload)` | `HandleInput` | diff | Compared `x, y` to rounded `intPoint(PositionAt)` instead of continuous `PositionAt` |
| `cast(slot, ...)` | `Cast` | match | Handles slots `0, 1, 2, 10`; `HandlesSlot0Cast() == true`; `PrepareDisplacement` on R; no MP check on Space cast |
| (borrowed E isolation) | `SetBorrowedMode` | missing-in-go | Needed for `borrowed_e_rules.py` (`58: ('_curse',)`) |

## Go-vs-Python Findings

### High
1. **Missing `arena.ResourceProvider` (`AddResource`) and wrong stasis check in `addMP`** (`medusa.go:123-128`):
   - Python `_resource(self, delta)` checks only `getattr(self, 'noel_box', None)` (`NoelBoxID != 0`), NOT `in_stasis()`. Go's `addMP` checked `self.InStasis(nowMS)` which wrongly blocked Medusa MP regen/gain/drain during `DoraTravel` or buff `357402`.
   - `MedusaBehavior` also did not implement `arena.ResourceProvider` (`AddResource`), preventing `actor.go` (e.g. Athena shield refund at `actor.go:2696`) and other kits (`doraemon.go`, `timegoddess.go`, `lubu.go`, `medusa.go` mirror) from mutating Medusa's MP via `ResourceProvider`.
2. **Missing `IsChanneling() bool` method on `MedusaBehavior`** (`medusa.go`):
   - `TankActor.IsChannelingOrReady()` (`actor.go:215`) and bot AI (`controller.go`, `profiles_ai01_20.go:288`, `execution.go:37`, `guild_ai.go:51`) check `IsChanneling() bool`. Without it, `IsChannelingOrReady()` returned `false` while Medusa channeled Space (`333301`).
3. **`drainMP` gated `ResourceProvider.AddResource` behind `target.MaxMP > 0`** (`medusa.go:257-263, 275-281`):
   - Behaviors such as `IchigoBehavior` set `self.MP = 150` on spawn without populating `self.MaxMP`, leaving `target.MaxMP == 0`. Python `_drain_mp` checks `hasattr(target, '_resource')` unconditionally. Checking `target.MaxMP > 0` before `ResourceProvider` caused Medusa's curse/E to skip draining MP from such targets.
4. **Missing `arena.BorrowableBehavior` (`SetBorrowedMode`)** (`medusa.go`):
   - `borrowed_e_rules.py:239` disables `_curse` when Kakashi borrows Medusa E (`10000058`). `kakashi.go:1122-1124` invokes `SetBorrowedMode(true)` on the donor behavior. Without `SetBorrowedMode`, borrowed Medusa E would apply `_curse` (penetration debuff, petrify, MP steal/gain) and emit/overwrite Medusa slot-1 charge metadata on Kakashi.

### Medium
5. **`RejectBuff` missing `SourceID`, `HandleInput` aim check rounding, and minor cleanup** (`medusa.go:203, 225, 314, 324, 371-374`):
   - `RejectBuff` in `curse` passed `arena.BuffSpec{EffectType: 49}` without `SourceID: self.ID`.
   - `HandleInput` (`MsgCBattleAim`) compared against `intPoint(self.PositionAt(nowMS))` instead of `self.PositionAt(nowMS)` (`float64(x) != cur.X || float64(y) != cur.Y`).
   - `Update` referenced `m.cat` directly without falling back to `a.Catalog` if `m.cat == nil`.
   - `OnBulletHit` had an unused `mult` float64 variable.

## Fixes Applied

1. Added `AddResource(a *arena.Arena, self *arena.TankActor, delta int, _ int64)` implementing `arena.ResourceProvider` in `server-go/internal/domain/tanks/medusa.go`, checking only `self.NoelBoxID != 0` (matching Python `getattr(self, 'noel_box', None)` rather than `InStasis`), clamping `[0, MaxMP]` with `iMp` fallback, and routed `addMP` through it.
2. Added `IsChanneling() bool` (`return m.channel != nil`) on `MedusaBehavior` so `TankActor.IsChannelingOrReady()` and bot checks recognize Space channel (`333301`).
3. Extracted `drainMP(a, target, amount, nowMS)` so `arena.ResourceProvider` targets are drained via `AddResource` unconditionally even when `target.MaxMP == 0` (e.g. `IchigoBehavior`), keeping `target.MaxMP > 0` fallback only for non-`ResourceProvider` targets.
4. Added `borrowed bool` and `SetBorrowedMode(borrowed bool)` (`arena.BorrowableBehavior`) to `MedusaBehavior`, disabling `curse` in `OnBulletHit` and suppressing Medusa slot-1 charge/CD mutations & emissions in `syncECharge`, `syncCooldownSlots`, `emitCD`, `CooldownPacket`, and `Cast`.
5. Passed `SourceID: self.ID` to `RejectBuff` in `curse`, compared exact `self.PositionAt(nowMS)` in `HandleInput` (`MsgCBattleAim`), added `a.Catalog` fallback in `Update`, and removed the unused `mult` variable in `OnBulletHit`.
6. Added comprehensive `HandleInput`-based lifecycle parity tests in `server-go/internal/domain/tanks/medusa_parity_test.go` covering `ResourceProvider`, `NoelBoxID` vs `DoraTravel`/`357402`, 5-hit petrify + 6th-hit mark reset with persistent 5-stack penetration debuff, `drainMP` on `MaxMP == 0` `ResourceProvider`, E bounce chain + `800ms` refund + `ShiftAll`, `SetBorrowedMode(true)` isolation, Space channel + `MsgCBattleAim` steering + 3-snake hits + external silence `endChannel`, and R windup death interrupt (`S1583`) + respawn reset.

## Shared-File Issues (Deferred to Phase 3)

1. `server-go/internal/domain/tanks/borrowed_e_rules.go:320` & `server-go/internal/domain/tanks/kakashi.go:913-923` (`isDonorPending`): `isDonorPending` only checks active `bullet` projectiles for `10000070` and `10000049`. When Kakashi borrows Medusa E (`10000058`), `kakashi.go` clears `activeBorrow` and prunes the borrow session at the end of the cast tick (`Update`) before the `333201` projectile hits, so `MedusaBehavior.OnBulletHit` never runs for Kakashi (preventing bounce `333211`, 10 MP drain, and `ERefundScale: 1.25` cooldown refund).
2. `server-go/internal/domain/tanks/pea.go`: `PeaBehavior` defines an unexported `addMP` instead of implementing `arena.ResourceProvider` (`AddResource`). As a result, when Medusa drains Pea (`10000033`) to `0` MP via `_curse` or `E`, `medusa.go` falls back to `target.AddMP`, which does not trigger `endGatling` immediately at the hit timestamp (unlike `medusa_actions.py:138-143`).
3. `server-go/internal/domain/arena/actor.go:2134` (`Respawn`): Go `Respawn` does not re-emit `S1572` cooldown packets for all slots (unlike `tank_actions.py:1436`).
4. `server-go/internal/domain/arena/actor.go:3497` (`HandleInput` `MsgCBattleSkill`): `req.Start` truncates `pos.X, pos.Y` with `int(...)` rather than passing continuous float coordinates.

## Known Python Bugs (ADR-0005)

1. `medusa_actions.py:154`: E hit cooldown refund subtracts a fixed `800` ms (`10%` of base `8000` ms) even when Crystal/BattleLevel CDR reduced the charge regen period below `8000` ms. Ported faithfully (`m.eNextCharge.AtMS - 800`).
2. `medusa_actions.py:292`: `medusa_gaze` calls `self._curse(target, now)` after `self.damage(...)`, so even if the `1.87` energy damage kills `target`, Medusa still executes `_drain_mp(target, 5)` and gains `+5` MP (`self._resource(5)`). Ported faithfully.
3. `medusa_actions.py:196-234`: `333311` Space snakes do not check `wall_contact` in `_flight`, while `BattleArena.tick` (`_water_blocked_flight`) still clips them on water walls (`piercingStep` with `ThroughWalls: true` matches this).

## Skill Description vs Python Discrepancies

1. **Passive (`333101`) vs R Passive (`333401`) vs Buff `333121..333124` duration & regen**:
   - `333101` `szDesc` says curse marks last **2s** and Medusa regenerates **10 MP every 3s** (`150` max).
   - `333401` `szDesc` says curse marks last **3s** and Medusa regenerates **5 MP per second**.
   - `BuffTemplate_table.xml` has `333121..333124` with `iPersistTime="3000"` (3s) and `333112` with `iCoolTime="2000", iPersistTime="-1"`.
   - Python (`medusa_actions.py:125,130,240-241`) uses **2000ms** for both `333112` and `333121..333124`, and regenerates **10 MP every 3000ms** (matching `333101`).
2. **R Petrify Buff `333402` description vs XML/Python**:
   - `BuffTemplate` `333402` `szBuffDesc` mentions "持续2秒", while its `iPersistTime` is `1000` (1s) and `[333401]` `szDesc` says "石化1秒". Python applies `333402` for `1000ms`.
3. **Space Cancel Skill `333331`**:
   - XML defines `333331` (`取消魔蛇之触`) and `333305` (`nRemoveEffect=333331`), while `333304` (`fEffectValB=5`) silences slots 0 and 2. Python `MedusaActions` does not expose manual Space cancellation; the channel ends only on `MP < 25`, external silence (`t != 333304`), or stun/death `interrupt`.
