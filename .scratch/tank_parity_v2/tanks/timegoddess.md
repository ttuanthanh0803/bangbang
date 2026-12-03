# Parity Review Report: `timegoddess` (`10000113` / `TimeGoddessActions`)

- **Python oracle**: `server/domain/actions/timegoddess_actions.py` (plus `hulu_actions.py` `HuluTurret`, `tank_actions.py`, `melee_common.py`)
- **Go implementation**: `server-go/internal/domain/tanks/timegoddess.go`
- **Go tests**: `server-go/internal/domain/tanks/timegoddess_parity_test.go`

---

## 1. Function Parity Table

| Python Symbol | Go Symbol | Status | Notes |
|---|---|---|---|
| `clear_line(actor, start, end, now)` | `timeClearLine(a, start, end, nowMS)` | `match` | Checks `WallContact(..., 0, nil, false)` and `RectContact(..., WaterWallRects, 0)`. |
| `TimeGoddessActions.__init__` | `NewTimeGoddessBehavior` | `match` | Initial MP=100 / `combatUntil` initialized in `OnSpawn`. |
| `TimeGoddessActions._cooldown(slot)` | `TimeGoddessBehavior.CooldownPacket` | `match` | S1572 `<IBbQQI` (26B) with `SLOTS[slot]` and `count=-1`. |
| `TimeGoddessActions._resource(delta)` | `TimeGoddessBehavior.AddResource` / `resource` | `match` | Clamps `[0, 100]`, checks `Alive` & `InStasis`, emits scene MP on change. |
| `TimeGoddessActions.on_spawn(now)` | `TimeGoddessBehavior.OnSpawn` | `diff` | Missing `self.MaxMP = 100` (needed for `entry_snapshot.go` `max_mp`). |
| `TimeGoddessActions.on_combat(now)` | `(missing)` | `missing-in-go` | Missing `OnCombat` & `OnDamageDealt` (Python `TankActions.damage` calls `self.on_combat(now)` when `amount > 0`). |
| `TimeGoddessActions.on_damage(...)` | `TimeGoddessBehavior.OnDamage` | `match` | Refreshes `combatUntil = nowMS + 4000` when `!a.Finished()` and `PotentialDamage > 0`. |
| `TimeGoddessActions._flight(flight, now)` | `TimeGoddessBehavior.HandleFlight` | `diff` | Ally filter checked `IsNPC` without `NPCTemplateID != 0`; `389201` delegates to shared `piercingStep`. |
| `TimeGoddessActions._impact(flight, target, now)` | `TimeGoddessBehavior.impact` | `diff` | `WaterWallRects` hoisted outside enemy loop; ally filter lacked `NPCTemplateID != 0`; `RestoreHP` passed `self` instead of `ally` as `src` (S1605 `CreditID`). |
| `TimeGoddessActions._event` (`time_energy`, `time_reload`, `time_rewind`) | `stepEnergy` + inline closures in `Cast` | `diff` | `time_rewind` captured `ally.HP` pointer directly instead of `cloneDecimal(ally.HP)`. |
| `TimeGoddessActions.cast` | `TimeGoddessBehavior.Cast` | `diff` | Slot 2 lacked `NPCTemplateID != 0`; slot 10 ran `SpawnSummon` (`OnSpawn`) before setting `NPCTemplateID`, `Stats`, `MaxHP`, `HP`, `LastSpeed`, `LastInterval`, `Cooldowns`, and before emitting `S1556`. |
| `TimeGuardian.snapshot(now)` | `timeGuardianBehavior.OnSpawn` (`EncodeSpawnObject`) | `diff` | Emitted in `Cast` after `OnSpawn` (buffs `389402`/`389403`) instead of before buffs. |
| `TimeGuardian.taunt_attack(target, now)` | `(no TauntAttack method)` | `match` | Healer guardian does not acquire attacks from Wolf taunt. |
| `TimeGuardian.on_spawn(now)` | `timeGuardianBehavior.OnSpawn` | `diff` | Missing `NPCTemplateID=389401`, stats/HP/speed/interval/cooldowns setup, and `S1556` ordering; caused spurious `S1554`/`S1560`. |
| `TimeGuardian._event` (`time_guardian`) | `timeGuardianBehavior.step` | `diff` | Ally filter lacked `NPCTemplateID != 0`; `RestoreHP` passed `cur` instead of `ally` as `src` (S1605 `CreditID`). |
| `HuluTurret._set_motion` / `move_destination` (inherited) | `timeGuardianBehavior.PositionOverride` | `missing-in-go` | Missing `PositionOverride` caused `TimeGuardian` to be displaceable by pulls/pushes. |
| `HuluTurret.commit_hp` (inherited) | `timeGuardianBehavior.OnDeath` | `match` | Appends `uint32(self.ID)` to `SceneUpdate.Removed`. |
| — | `TimeGoddessBehavior.HandlesSlot0Cast` | `extra-in-go` | Prevents `TankActor.executeCast` generic slot-0 fallback on rejected casts. |
| — | `timeGuardianBehavior.SpeedOverride`, `RejectBuff` | `extra-in-go` | Enforces `iSpeed=0` and rejects `50353` auto-move lock. |

---

## 2. Go-vs-Python Findings

### High
1. **Missing `OnDamageDealt` / `OnCombat` on `TimeGoddessBehavior`** (`timegoddess.go:146-150`):
   In Python, `TankActions.damage()` (`tank_actions.py:1232`) calls `self.on_combat(now)` whenever `amount > 0`, extending `time_combat_until = now + 4000` when a `389100` or `389201` projectile lands up to 500–900ms after cast. Go only updated `combatUntil` in `Cast` and `OnDamage`, allowing out-of-combat MP regeneration to resume prematurely.
2. **Broken `TimeGuardian` `OnSpawn` initialization order, missing `NPCTemplateID=389401`, and out-of-order packets** (`timegoddess.go:46-49, 345-373`):
   `SpawnSummon` calls `OnSpawn` immediately inside `AddActor`. Because `timegoddess.go` configured `MaxHP`, `HP`, `LastSpeed`, `LastInterval`, `Cooldowns`, `Stats`, and `EncodeSpawnObject` only *after* `SpawnSummon` returned:
   - `g.NPCTemplateID` was never set to `389401` (breaking `profiles_ai01_20.go` bot AI `NPCTemplateID == 0` hero checks and `skin_effects.go`).
   - `g.LastSpeed` remained `165` during `applyBuffIDs(389402, 389403)`, causing `SyncSpeed` to emit spurious `S1554 StopMove` and `S1560 AttrSync` packets.
   - `S1558` buffs (`389402`, `389403`) were emitted before `S1556 EncodeSpawnObject`.
   - `g.Stats` did not inherit flat crystal/military/guild/skin/booster modifiers from `self.Stats`.
3. **Missing `PositionOverride` on `timeGuardianBehavior`** (`timegoddess.go:27-45`):
   Python `TimeGuardian` inherits `HuluTurret._set_motion` and `move_destination`, making it immovable. Without `PositionOverride`, displacement skills could alter `PositionAt` for `TimeGuardian`.

### Medium
4. **Missing `self.MaxMP = 100` in `TimeGoddessBehavior.OnSpawn`** (`timegoddess.go:125-131`):
   Left `self.MaxMP == 0`, causing `entry_snapshot.go` to serialize `max_mp = 0` instead of `100` (`iMp=100`).
5. **Wrong `src` passed to `RestoreHP` in `impact` and `timeGuardianBehavior.step`** (`timegoddess.go:74, 191`):
   Python `ally.restore_hp(...)` calls `ally.commit_hp(...)` with `credit = None`, so `S1605` `CreditID` is `ally.id`. Go passed `self`/`cur`, changing `S1605` `CreditID`.
6. **Summon filtering and AoE water-wall re-entrancy** (`timegoddess.go:68, 167, 187, 213, 317`):
   - Ally/target filters checked `IsNPC` without `NPCTemplateID != 0`.
   - `impact` hoisted `a.WaterWallRects(nowMS)` outside the enemy AoE loop instead of evaluating per enemy like Python.

### Low
7. **Defensive snapshot cloning / formatting** (`timegoddess.go:320, 364-366`):
   - `Cast` slot 2 captured `ally.HP` pointer without `cloneDecimal(ally.HP)`.
   - `Cast` slot 10 formatted decimal stats with `.String()` instead of `pycompat.FormatString` (`.Text('f')`).

---

## 3. Fixes Applied
(To be applied in `server-go/internal/domain/tanks/timegoddess.go` and verified with `timegoddess_parity_test.go`.)
- Implement `OnCombat` and `OnDamageDealt` on `TimeGoddessBehavior` so dealing damage (`PotentialDamage > 0`) refreshes `combatUntil = nowMS + 4000`.
- Set `self.MaxMP = 100` in `TimeGoddessBehavior.OnSpawn`, and guard `!t.combatUntil.Active || dueMS >= t.combatUntil.AtMS` in `stepEnergy`.
- Add `PositionOverride(int64) (geometry.Point, bool)` to `timeGuardianBehavior` returning `g.spawn, true`.
- Initialize `timeGuardianBehavior` with `spawn`, `stats` (cloned from `self.Stats` with combat-stat snapshot overrides), `hp` (`0.5 * self.MaxHP`), and `egAtk`; pass `NPCTemplateID: 389401` in `SummonConfig`; inside `timeGuardianBehavior.OnSpawn`, set `NPCTemplateID`, `Stats`, `MaxHP`, `HP`, `LastSpeed = 0`, `LastInterval = 1000`, delete cooldowns, emit `S1556 EncodeSpawnObject`, then apply `389402`/`389403`, then queue `step`.
- Pass `ally` as `src` to `ally.RestoreHP` in `impact` and `timeGuardianBehavior.step`.
- Check `IsNPC || NPCTemplateID != 0` in `HandleFlight`, `impact`, `Cast` (slot 2), and `timeGuardianBehavior.step`; move `a.WaterWallRects(nowMS)` inside the enemy AoE loop in `impact`; clone `ally.HP` in `Cast` slot 2.

---

## 4. Shared-File Issues (Deferred to Phase 3)
1. **`server-go/internal/domain/tanks/factory.go` (`piercingStep`, lines 421-432)**:
   `piercingStep` checks `a.WaterWallRects(nowMS)` even when `proj.ThroughWalls == true`, whereas Python `melee_common.py:piercing_step` only checks `wall_contact` when `not flight.get('through_walls')` and does not check `water_rects`. This can block TimeGoddess E (`389201`) on a ThuyTinh water wall in Go unlike Python.
2. **`server-go/internal/domain/arena/actor.go` (`Damage`, line 2610)**:
   Python `TankActions.damage` calls `self.on_combat(now)` before `block_hit`, `map_shield_hits`, `416313` conversion, and `prevent_lethal_hit`. Go has no `OnCombat` call before `BlockHit`, only `OnDamageDealt` at line 2789.
3. **`server-go/internal/domain/arena/actor.go` (`SyncSpeed` / `MoveDestination`)**:
   - `TankActor.SyncSpeed` emits `S1560` on `LastInterval` changes even for `AcctID == 0` summons (Python `HuluTurret.sync_speed` returns `[]`).
   - `TankActor.MoveDestination` / `SetMotion` do not consult a behavior immovability hook (handled via `PositionOverride` on `PositionAt`, matching `hulu.go` and `minion.go`).
4. **Sibling tank `ResourceProvider` gaps for Space (`389301`) +100 energy restore**:
   Python `timegoddess_actions.py:250-255` grants `+100` resource to any ally with `_resource` except `10000104` (Falcon) and `10000060` (Minion). In Go, the following sibling tanks have `_resource` in Python but do not yet implement `arena.ResourceProvider` (`AddResource`): `pea.go` (`10000033`), `spider.go` (`10000008`), `optimus.go` (`10000062`), `zhuge.go` (`10000058`), `edwina.go` (`10000107`), `sasuke.go` (`10000038`), and `kakashi.go` (`10000055`).

---

## 5. Known Python Bugs (ADR-0005)
1. **Slot 1 (`389201`) uses `through_walls=True`**:
   `timegoddess_actions.py:216` shares `shoot(..., through_walls=True)` across `slot in (0, 1)`, making E (`389201`) pierce walls as well as basic attacks (`389100`), even though only the basic attack passive (`389401`) specifies piercing obstacles. Faithfully kept in Go (`ThroughWalls: true`).
2. **Asymmetric wall check in `389100` AoE explosion (`_impact`)**:
   Enemy targets in the `144px` explosion only check `water_rects(now)` (ignoring static walls), while allied targets in the same explosion check `clear_line` (both static walls and water walls). Faithfully kept in Go.

---

## 6. Skill Description vs Python Discrepancies
1. **Passive `[389101]` 战场援助 vs `[389401]` 被动效果 & Python**:
   - `[389101]` `szDesc` says +25% basic range, explosion damage/heal better closer to center, and 1.5s auto-reload.
   - Python implements `[389401]`'s passive rules and Buff `389121` (`iPersistTime=1000`): +50% range (`720px`, piercing walls), damage scaling `50%..100%` increasing with distance from caster (ignoring reductions at `>=720px`), flat `100%` `iEgAtk` heal to allies, and `1000ms` (1s) reload.
2. **Skill `[389201]` 时间干扰**:
   - `szDesc` does not mention piercing walls (`through_walls=True` in Python) or the `1000ms` grace period (`iStartClTime=1000` on Buff `389203`, enforced in `tank_actions.py:1328`) before damage breaks sleep.
3. **Skill `[389301]` 时光回溯**:
   - `szDesc` does not mention the `clear_line` requirement from both caster and target point, or excluding Falcon (`10000104`) and Minion (`10000060`) from the +100 resource restore.
4. **Skill `[389401]` 时光守护 & `[389411]` 时光守护技能**:
   - `[389401]` `szDesc` does not state the `144px` basic explosion radius, `4000ms` out-of-combat delay, or `+10 MP / 500ms` regen rate (from Buffs `389131`/`389141`).
   - `[389411]` XML has `iSelectRange=240`, whereas Python `TimeGuardian._event` heals allies within `300px` (`clear_line`).
   - Buff `389403` `szBuffDesc` says `每秒失去100点生命值`, while its XML `fFixParam=-0.08` (8% `max_hp`/s), which Python implements (`self.max_hp * D('.08')`).
