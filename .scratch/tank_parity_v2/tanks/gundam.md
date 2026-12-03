# Tank Parity Review: `gundam` (`10000019` / `GundamActions` / `GundamBehavior`)

- **Python Oracle**: `server/domain/actions/gundam_actions.py`
- **Go Target**: `server-go/internal/domain/tanks/gundam.go`
- **Go Tests**: `server-go/internal/domain/tanks/gundam_parity_test.go`
- **Cross-File References**:
  - `server/domain/battle/tank_actions.py` (line 1640: Gundam R bullet `302911` stops at walls via `through_walls=False`)
  - `server/domain/battle/borrowed_e_rules.py` (line 220: `10000019` disables `on_bullet_hit` when borrowed by Kakashi)
  - `server-go/internal/domain/tanks/borrowed_e_rules.go` (line 39: `SuppressOnBulletHit: true`, `gundam.go:120` `if g.borrowed { return }`)
  - `server-go/internal/domain/tanks/kakashi.go` (line 830: `SetBorrowedMode(true)`)
  - `server/domain/battle/battle_runtime.py` (line 383), `server/domain/actions/robo_actions.py` (line 18) — Robo / NPC spawns use `10000019` stats/behavior wrapper separately

---

## Function Parity Table

| Python (`gundam_actions.py`) | Go (`gundam.go`) | Status | Notes |
|---|---|---|---|
| `GUNDAM`, `EXTRA_MISSILE_CHANCE`, `SLOTS` | `gundamSlots`, `gundamExtraMissileOdds` | `match` | `10000019`, `0.25`, `{0: 302600, 1: 302701, 2: 302801, 10: 302901}` |
| `__init__` | `newGundamBehavior` + `OnSpawn` + `syncCooldownSlots` | `match` (with low nil-catalog fallback diff) | Loads `skills`, `effects`, `comboBuffRow`; registers `comboUntil`; initializes cooldown slots. Nil-catalog fallback defaults in `gundam.go` did not match XML values (`5000` vs `10000`, `"0"`/`"0.5"`/`"1"` vs `"1.5"`/`"0.90"`/`"1.22"`/`"4.45"`, etc.). |
| `_cooldown` | `CooldownPacket` | `match` | Encodes `S1572` with `gundamSlots[slot]`, `slot`, `-1`, `max64(0, self.CooldownEnd(slot))`, `0`, `self.ID`. |
| `blocked` | `Blocked`, `IsReady` | `match` | Returns `g.readyID != 0` alongside `TankActor.Blocked`. |
| `on_death` | `OnDeath` | `match` | Clears `readyID`, `comboTarget`, `comboCount`, `comboUntil`. |
| `update` | `Update` | `match` | Clears `comboTarget`, `comboCount`, `comboUntil` when `nowMS >= g.comboUntil.AtMS`. |
| `interrupt` | `Interrupt` | `match` | Clears `readyID`, sets slot 2 CD with `iSkillBreakCoolTime` (`10000ms` via `SkillCooldown`), emits `S1583` + `S1572`. |
| `_clear_marks` + `on_bullet_hit` | `OnBulletHit` | `match` | `borrowed` guard; `302911` applies `302912` slow; guards `Proc`, `Basic`, `Alive`, `SourceGeneration`, `target.Alive`; 3-hit per-target combo with `1000ms` window (`302601`, `302602`, `302612` + `1.5*power` basic energy damage); 25% RNG proc of `302602` (`0.90*power`, `Proc: true`). |
| `cast` (`slot == 0`) | `Cast` (`case 0`) + `HandlesSlot0Cast` | `match` | Uses `FireIntervalMS`, shoots `302600` with `SpeedMultiplier: 2`, `1.5*power` energy basic damage. |
| `cast` (`slot == 1`) + `_event('missile')` | `Cast` (`case 1`) | `match` | Validates enemy alive/targetable/range `600`; sets `6000ms` CD; queues 4 missiles at `+500, +1000, +1500, +2000ms` using cast-time `power`; emits `SkillEvent`. |
| `cast` (`slot == 10`) | `Cast` (`case 10`) | `match` | Sets `8000ms` CD; shoots `302911` (`1.22*power` basic energy); recoils `300px` opposite aim, clamps to bounds, `PrepareDisplacement(false, false)`, wall-clips with `TankContactRadius`, rounds, `SetMotion(kind=3, speed=960)`, sets `ForcedUntil`, emits `MoveEvent(kind=3)`. |
| `cast` (`slot == 2`) + `_event('laser')` | `Cast` (`case 2`) | `match` | Sets `25000ms` CD; `castSerial`/`readyID`; `PrepareDisplacement(false, false)`; sets `Position = body`, `Motion = nil`; queues laser at `+500ms`; emits `MoveEvent(kind=5, speed=0, dir=8)` + `SkillEvent(ready=1)`; laser hits `StripHitCircleDistance <= 36` (`length=528`, `halfW=36`) for `4.45*power` energy skill damage. |
| (Go extension) `SetBorrowedMode` | `SetBorrowedMode` | `extra-in-go` | Required by `arena.BorrowableBehavior` so Kakashi borrowed E suppresses `OnBulletHit` (matches Python `borrowed_e_rules.py:220`). |

---

## Go-vs-Python Findings

### Critical / High / Medium
None. All combat math, timers, `arena.Deadline` registration & `ShiftAll` propagation, packet layouts (`1572`, `1583`, `1564` moves/fires/skills), iteration order (`ActorsInOrder`), target filtering, interrupt/death/respawn cleanup, and Kakashi borrowed-E suppression match Python `gundam_actions.py`.

### Low
1. **Nil-catalog fallback defaults in `gundam.go` differ from XML**:
   - `gundam.go:113`: `iSkillBreakCoolTime` fallback `5000` vs XML `10000`.
   - `gundam.go:135`: `iPersistTime` (buff `302601`) fallback `5000` vs XML `1000`.
   - `gundam.go:142`: `302611.fAddVal` fallback `"0"` vs XML `"1.5"`.
   - `gundam.go:152, 221`: `302701.fAddVal` fallback `"0"` / `"0.5"` vs XML `"0.90"`.
   - `gundam.go:183`: `302701.iRange` fallback `500` vs XML `600`.
   - `gundam.go:196`: `iCoolTime` shared fallback `8000` (XML: `302701=6000`, `302801=25000`, `302901=8000`).
   - `gundam.go:202`: `302600.fAddVal` fallback `"1"` vs XML `"1.5"`.
   - `gundam.go:217`: `302701.iCount` fallback `3` vs XML `4`.
   - `gundam.go:218`: `302701.iInterval` fallback `150` vs XML `500`.
   - `gundam.go:250`: `302911.fAddVal` fallback `"1"` vs XML `"1.22"`.
   - `gundam.go:298`: `302801.iReadyTime` fallback `200` vs XML `500`.
   - `gundam.go:312`: `302801.fAddVal` fallback `"1"` vs XML `"4.45"`.
   - Impact: Zero impact in normal runs where `cat != nil`, but aligning nil-catalog fallbacks with XML prevents subtle drift in catalog-less unit tests.

---

## Fixes Applied

1. Updated `server-go/internal/domain/tanks/gundam.go` nil-catalog fallback defaults (`iSkillBreakCoolTime=10000`, `iPersistTime=1000`, `iRange=600`, `iCount=4`, `iInterval=500`, `iReadyTime=500`, per-slot `iCoolTime` `6000/25000/8000`, and `fAddVal` `"1.5"`/`"0.90"`/`"1.22"`/`"4.45"`) to match `SkillTemplate_table.xml`, `EffectTemplate_table.xml`, and `BuffTemplate_table.xml`.
2. Expanded `server-go/internal/domain/tanks/gundam_parity_test.go` with full E2E Python-oracle parity tests via `arena.HandleInput` (`MsgCBattleAttack` / `MsgCBattleSkill` / `MsgCBattleMove`):
   - Slot 0 basic attack speed (`2320`), 3-hit per-target combo (`302601` -> `302602` -> `302612` + `1.5*power`), target switch reset, 1000ms combo expiry (`Update`), 25% RNG extra missile (`302602` no-recursion), exact Python HP (`5513.588`, `5098.529`, `4712.708`).
   - Slot 1 homing missiles (`302701`): range/untargetable checks, 4 missiles at `+500..+2000ms`, exact Python HP (`4868.356`).
   - Slot 2 laser cannon (`302801`): `500ms` windup blocking move/attack/skills, capsule hit & exact Python HP (`5003.412`), stun interrupt (`S1583` + `S1572` `10000ms` break CD) cancelling laser, death interrupt & respawn reset.
   - Slot 10 rapid retreat (`302901`): `302911` projectile + `302912` 50% slow + wall block + recoil motion (`(444,612) -> (252,612)`, `kind=3`, `ForcedUntil`), exact Python HP (`5562.012` after R bullet, `5406.365` after extra missile proc).
   - `ShiftAll` pause/resume across Space windup, E missiles, and combo expiry.
   - Kakashi borrowed E suppression (`SetBorrowedMode(true)`): fires missiles without 3-hit mark or 25% extra missile.

---

## Shared-File Issues (Deferred to Phase 3)

None identified for Gundam.

---

## Known Python Bugs (ADR-0005)

1. **Space (`302801`) laser target loop omits `is_area_targetable()`**: `server/domain/actions/gundam_actions.py:155` checks only `if not target.alive or target.camp == self.camp: continue`, so stealthed/untargetable (non-stasis) enemies inside the laser rectangle are still hit. Go faithfully ports this at `gundam.go:314`.
2. **Gundam R (`302911`) stops at walls**: `server/domain/battle/tank_actions.py:1640-1641` explicitly keeps `through_walls=False` as a user-approved temporary rule. Go faithfully matches this.

---

## Skill Description vs Python Discrepancies

1. **`Effect 302600` (`nNextRate=40`) & `Skill 302602` desc ("4发跟踪弹，每发60%能量伤害") vs `Skill 302701` desc ("25%几率额外发射一发跟踪弹")**:
   - Python (`gundam_actions.py:14, 101-115`) uses `EXTRA_MISSILE_CHANCE = 0.25` (from `302701` desc) and fires 1 missile (`302602`) dealing `Effect 302701` `fAddVal = 0.90` (90% energy damage), rather than 40% chance / 4 missiles / 60%. Go matches Python.
2. **`Skill 302601` / `302901` passive ("普攻的子弹飞行速度提升100%")**:
   - Python (`gundam_actions.py:207`) applies `speed_multiplier=2` (+100%) only to slot 0 (`302600`), while `302701` (E) and `302911` (R), despite also having `basic=True` / `nProperty=1` ("普攻"), fire at `speed_multiplier=1`. Go matches Python.
3. **Combo mark persistence & proc scope**:
   - `Skill 302901` passive describes "普通攻击连续命中同一个目标的第3次会造成额外150%的能量伤害" without specifying the 1-second window (`BuffTemplate 302601 iPersistTime=1000`) or that E (`302701`) and R (`302911`) also advance the counter and proc the 25% extra missile (while the proc missile `302602` does not recurse). Go matches Python.
