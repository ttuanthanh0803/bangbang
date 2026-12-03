# Parity Review Report: `tank_noel` (10000054)

- **Tank**: `noel` (`key=tank_noel`, `tank_id=10000054`, `class=NoelActions`)
- **Python Oracle**: `server/domain/actions/noel_actions.py` (+ `server/domain/actions/hulu_actions.py::HuluTurret`, `server/domain/battle/tank_actions.py`, `server/domain/battle/battle_runtime.py`, `server/domain/battle/borrowed_e_rules.py`)
- **Go Implementation**: `server-go/internal/domain/tanks/noel.go`
- **Go Tests**: `server-go/internal/domain/tanks/noel_parity_test.go`

---

## Function Parity Table

| Python Function | Go Function | Status | Notes |
|---|---|---|---|
| `NoelActions.__init__` | `newNoelBehavior` | `match` | `eCount=3`, `rCount=3`, `ready=nil`, `eNextCharge`/`rNextCharge` inactive. |
| `NoelActions._cooldown` | `NoelBehavior.CooldownPacket` / `emitCD` | `diff` | `emitCD` suppressed `S1572` inside `Update` because `Arena.Tick` sets `a.ActiveCaster = actor` (`CurrentSlot = -1`); missing `borrowed` guard. |
| `NoelActions.on_spawn` | `NoelBehavior.OnSpawn` | `diff` | Iterated `noelSlots` map in non-deterministic order; missing `deadlinesRegistered` tracking. |
| `NoelActions.blocked` | `NoelBehavior.Blocked` | `match` | Returns `n.ready != nil`. |
| `NoelActions._speed` | `NoelBehavior.Speed` | `match` | Returns `0` when `n.ready != nil`. |
| `NoelActions.interrupt` | `NoelBehavior.Interrupt` | `match` | Emits `S1583` (`EncodeInterrupt`), clears `n.ready`, calls `SyncSpeed`. |
| `NoelActions.on_control` | `NoelBehavior.OnControl` | `match` | Interrupts `ready` on effect types `35`/`66` matching slot bit (`2` for E, `8` for R) or `mask == 0`. |
| `NoelActions.update` | `NoelBehavior.Update` | `diff` | Charge refill `emitCD` was silently dropped by `a.ActiveCaster == self` guard in `emitCD`. |
| `NoelActions._gift` | `NoelBehavior.dropGift` | `diff` | Missing `borrowed` suppression (`borrowed_e_rules.py: 54: ('_gift',)`). |
| `NoelActions._gift_reward` | `NoelBehavior.applyGiftReward` | `match` | Purple `329113`, Green shield `329114` (`0.2*MaxHP`), Red `329105` (`round(rem*0.8)`), `-500ms` on E/R/Space when Noel alive, same gen, not in stasis. |
| `NoelActions._box_hit` | `HandleFlight` (`329301`) | `diff` | Missing `target.NPCTemplateID != 0 || target.IsMapObject` guard alongside `IsNPC || IsSummon`. |
| `NoelActions._flight` (`329100`) | `HandleFlight` (`329100`) | `match` | Falls back to default `TankActor.FlightStep`. |
| `NoelActions._flight` (`329201`) | `HandleFlight` (`329201`) | `diff` | Checked `tgt.TankID == 20017/20006/329303` instead of `tgt.NPCTemplateID == 20017/20006/329303`; missing `WaterWallRects` block handling. |
| `NoelActions._flight` (`329401`, gifts) | `HandleFlight` (`default`) | `diff` | Missing `CheckAbsorbed` for gift projectiles and missing `WaterWallRects` block handling for `329401` and gifts. |
| `NoelActions._event` (`noel_cast`) | `Cast` queued callback | `match` | `50ms` windup check, `SyncSpeed`, E self-heal `2.25*power`, `Shoot` (`2.25` / `1.65`), E self-hit exclusion. |
| `NoelActions._event` (`noel_pickup`) | `HandleFlight` (`pollGift`) | `diff` | Missing `tgt.NPCTemplateID != 0` check in pickup filter. |
| `NoelActions._event` (`noel_box`) | `NoelBehavior.spawnBox` | `diff` | Missing `NPCTemplateID = 329303` / `IsNPC = true`, `LastSpeed = 0`, `LastInterval`, `Cooldowns` clear on box; `8000ms` release timer queued after `ApplyBuff` instead of before. |
| `NoelActions.cast` | `NoelBehavior.Cast` | `diff` | Missing `BorrowableBehavior` (`SetBorrowedMode`) isolation; missing `RegisterDeadline` fallback for borrowed mode. |
| `NoelBox.snapshot` | `spawnBox` `EncodeSpawnObject` | `match` | Exact 35-byte `S1556` layout (`template=329303`, `hp=6000`, `max_hp=6000`). |
| `NoelBox.reject_buff` | `NoelBoxBehavior.RejectBuff` | `diff` | Only rejected enemy buffs; did not reject shield buffs (`nEffectType == 28`, `359201`) or `50353` speed lock. |
| `NoelBox.cc_immune` | `NoelBoxBehavior.CCImmune` | `match` | Returns `true`. |
| `NoelBox.on_spawn` | `BaseBehavior.OnSpawn` | `match` | No-op (does not trigger `HuluTurret.on_spawn`). |
| `NoelBox.cast` | `NoelBoxBehavior.Cast` | `match` | Returns `true` (no-op). |
| `NoelBox.restore_hp` | `NoelBoxBehavior.HealBlocked` | `match` | Returns `true`. |
| `NoelBox.add_shield` | `NoelBoxBehavior.RejectBuff` (partial) | `diff` | Go `TankActor` has no `ShieldBlocked` hook; mitigated in `RejectBuff` for buff-backed shields (`nEffectType == 28` and `359201`). |
| `NoelBox.hold` / `release` / `commit_hp` / `_event` | `NoelBoxBehavior.HoldTarget` / `CommitHP` | `diff` | `NoelBoxBehavior` lacked `PositionOverride` (from `HuluTurret._set_motion`/`move_destination`); `FreezeCooldowns` is shared-file limited (see Shared-File Issues). |
| (Borrowed E isolation) | `NoelBehavior.SetBorrowedMode` | `missing-in-go` | `NoelBehavior` did not implement `arena.BorrowableBehavior` (`borrowed_e_rules.go:49` expects `_gift` disabled). |
| (Death cleanup) | `NoelBehavior.OnDeath` | `extra-in-go` | Clears `n.ready = nil` (safe defensive extra matching `Interrupt` on death). |

---

## Go-vs-Python Findings

### High
1. **E (`329201`) checked `TankID` instead of `NPCTemplateID` for turret/box exclusions (`noel.go:322`)**
   - Python checks `target.info.get('npc_template') in (20017, 20006, 329303)`. Go checked `tgt.TankID == 20017 || tgt.TankID == 20006 || tgt.TankID == 329303`, which never matched Hulu turrets (`TankID=10000037, NPCTemplateID=20017`), Minion turrets (`TankID=10000060, NPCTemplateID=20006`), or Noel boxes (`TankID=10000054, NPCTemplateID=329303`), and `spawnBox` also left `box.NPCTemplateID = 0`.
2. **`NoelBehavior` did not implement `arena.BorrowableBehavior` (`SetBorrowedMode`)**
   - `borrowed_e_rules.py` disables `_gift` for donor `10000054` (`borrowed_e_rules.go:49`). Without `SetBorrowedMode`, Kakashi borrowing Noel E triggered `dropGift`, overwrote Kakashi's slot-1 `Charges`, and emitted Noel's `S1572`.
3. **Charge-refill `S1572` packets in `NoelBehavior.Update` were silently suppressed (`noel.go:109`)**
   - `Arena.Tick` sets `a.ActiveCaster = actor` and `a.CurrentSlot = -1` before calling `actor.Update`, so `emitCD`'s `if a.ActiveCaster == self { return }` dropped every charge-refill `S1572` packet. Changing the guard to `if n.borrowed || (a.ActiveCaster == self && a.CurrentSlot == slot) { return }` preserves deduplication during `executeCast` while emitting `Update` and `applyGiftReward` cooldown packets.

### Medium
4. **Missing `WaterWallRects` and `CheckAbsorbed` handling in `HandleFlight` (`noel.go:304-447`)**
   - Python's `BattleArena.tick` runs `_aquaman_absorbs` and `_water_blocked_flight` on all `kind='bullet'` flights (`329201`, `329401`, and gifts `329103/329104/329105`). Go skipped `WaterWallRects` for `329201`, `329401`, and gifts, and skipped `CheckAbsorbed` for gifts.
5. **`NoelBox` summon initialization & immovability (`noel.go:458-498`)**
   - `spawnBox` did not set `IsNPC: true` / `box.NPCTemplateID = 329303`, `box.LastSpeed = 0`, `box.LastInterval = box.FireIntervalMS(...)`, or clear `box.Cooldowns`, causing spurious `SyncSpeed` (`50353` / `StopMove` / `S1560`) packets on tick.
   - `NoelBoxBehavior` did not implement `PositionOverride` (needed to match `HuluTurret._set_motion`/`move_destination` pinning the box to its spawn coordinates).
   - The `8000ms` expiry callback in `spawnBox` was queued after `target.ApplyBuff` for `329305/329306/329304` instead of before, reversing same-tick heap order at `nowMS + 8000`.
   - `NoelBoxBehavior.RejectBuff` did not reject shield buffs (`nEffectType == 28`, `359201`) or `50353`.

### Low
6. **Non-deterministic map iteration in `OnSpawn` (`noel.go:133`) & incomplete NPC/map-object guards (`noel.go:284, 414`)**
   - `for s, sk := range noelSlots` iterated a Go map when populating `self.Cooldowns`.
   - `329301` hit check and `pollGift` pickup check did not also guard `NPCTemplateID != 0` / `IsMapObject`.

---

## Fixes Applied

1. Implemented `SetBorrowedMode(borrowed bool)` (`arena.BorrowableBehavior`) on `NoelBehavior`: suppresses `dropGift`, `syncCharges`, `emitCD`, and `CooldownPacket` in borrowed mode, and ensures `RegisterDeadline` runs on first `Cast` if not yet registered.
2. Fixed `emitCD` suppression guard to `if n.borrowed || (a.ActiveCaster == self && a.CurrentSlot == slot) { return }`.
3. Replaced `for s, sk := range noelSlots` in `OnSpawn` with deterministic slice `[]int{0, 1, 2, 10}`.
4. Fixed `329201` exclusion to check `tgt.NPCTemplateID == 20017 || tgt.NPCTemplateID == 20006 || tgt.NPCTemplateID == 329303` (as well as `isNoelBox`).
5. Added `WaterWallRects` (`_water_blocked_flight` semantics) to `329201`, `329401`, and gift flights (`329103/329104/329105`), plus `CheckAbsorbed` on gift flights.
6. Added `NPCTemplateID != 0 || IsMapObject` check to `329301` hit filter and `NPCTemplateID != 0` check to `pollGift`.
7. Updated `spawnBox` to set `IsNPC: true`, `box.NPCTemplateID = 329303`, `box.LastSpeed = 0`, `box.LastInterval = box.FireIntervalMS(a, nowMS)`, clear `box.Cooldowns`, and queue `8000ms` release before applying `329305/329306/329304`.
8. Added `PositionOverride` on `NoelBoxBehavior` and rejected shield buffs (`nEffectType == 28`, `359201`) and `50353` in `NoelBoxBehavior.RejectBuff`.

---

## Shared-File Issues (Deferred to Phase 3)

1. **`TankActor.FreezeCooldowns` (`server-go/internal/domain/arena/actor.go:742-757`) does not freeze behavior-level charge deadlines or clamp expired slot cooldowns to `nowMS` on release**:
   - Python `NoelBox.hold` saves `remaining_slots` (clamped `>= 0`) and `remaining_fields` (`e_count`, `r_count`, `space_count`, `*_next_charge`) from `vars(target)` and restores `now + remaining` on every tick.
   - Go `FreezeCooldowns` only shifts `CooldownSlot.End`, `NextCharge`, and `Gap`; behavior structs (`NoelBehavior`, `TsubasaBehavior`, `LegolasBehavior`, `SimayiBehavior`, etc.) store charge refill deadlines (`eNextCharge`, `rNextCharge`) on the behavior struct itself, so charges continue refilling during `NoelBox` stasis.
2. **`TankActor.AddBuffShield` / `AddShield` (`server-go/internal/domain/arena/actor.go:1782-1875`) lacks a `ShieldBlocked` hook on `TankBehavior`**:
   - Python `NoelBox.add_shield` overrides `add_shield` to return `[]`. Go `TankBehavior` has `HealBlocked` but no `ShieldBlocked` hook (mitigated in `NoelBoxBehavior.RejectBuff` for `AddBuffShield` templates with `nEffectType == 28` or `359201`, but direct `AddShield` calls are unblocked).
3. **`NoelBox` tombstone removal from `Arena.actors`**:
   - Python `HuluTurret._respawn` removes dead `NoelBox` from `arena.actors` once no pending events reference it; Go `SpawnSummon` leaves dead summons (`RespawnDelayMS == -1`) in `a.actors` with `Alive == false`.

---

## Known Python Bugs (ADR-0005)

1. **`NoelActions._box_hit` / `noel_box` keeps `source_generation` unused**:
   - `_box_hit` stores `source_generation=flight['source_generation']`, and `noel_box` does not check whether Noel respawned before spawning the box; faithful to Python.
2. **Basic attack (`329100`) scales from `iEgAtk` with `school='energy'`** rather than `iAttack` / `'physical'`; faithful to Python (`noel_actions.py:372, 377`).

---

## Skill Description vs Python Discrepancies

1. **`[329100]` 雪球 (Basic Attack)**: XML `szDesc` states `伤害类型：无 ... 普通炮弹，造成基础伤害`, whereas Python (`noel_actions.py:372, 377`) deals `school='energy'` damage scaling from `iEgAtk`.
2. **`[329101]` 礼物大派送 (Passive)**:
   - XML `szDesc` says picking up a gift reduces all of Noel's skill cooldowns by **1 second** (`1秒`), and Red gift reduces **other non-Space skills** by 20% (`减少其他非空格技能20%的冷却时间`).
   - Python (`noel_actions.py:109-119`), matching `[329401]`'s passive text (`0.5秒`, `所有技能(除军团技能)20%`) and `EffectTemplate_table.xml` (`329121-329123` `nEffectValB=500`), reduces E, R, and Space by **0.5s (500ms)** and Red gift reduces E, R, and Space remaining cooldown by **20%**.
3. **`[329201]` 麋鹿冲冲冲 (E)**: XML `szDesc` states `本技能对建筑无效` ("no effect on buildings"), whereas Python (`noel_actions.py:163`) specifically excludes `npc_template in (20017, 20006, 329303)` (Hulu turret, Minion turret, NoelBox) rather than all `map_object` actors.
4. **`[329301]` Hộp Quà Noel (Space)**: `BuffTemplate_table.xml` lists `iPersistTime=15000` on `329304`/`329305`/`329306` and defines unused `329310` (8%/s HP drain) and `329311` (Space silence), whereas Python applies `329304`/`329305`/`329306` with `duration=8000` (matching XML `szDesc` 8 seconds) and does not apply `329310`/`329311`.
5. **`[329401]` 疯狂雪球 (R)**: `EffectTemplate_table.xml` (`329401`/`329403`) specifies `fAddVal=1.5` (150%), whereas XML `szDesc` and Python (`noel_actions.py:257`) use **165%** (`D('1.65')`).
