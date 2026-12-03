# Tank Parity Report: Joker (`10000071`, `JokerActions`)

- **Python Oracle**: `server/domain/actions/joker_actions.py` (+ `tank_actions.py`, `combat_protocol.py`, `borrowed_e.py`, `borrowed_e_rules.py`)
- **Go Target**: `server-go/internal/domain/tanks/joker.go`
- **Go Tests**: `server-go/internal/domain/tanks/joker_parity_test.go`

---

## 1. Function Parity Table

| Python Symbol | Go Symbol | Status | Notes |
|---|---|---|---|
| `JokerActions.__init__` | `newJokerBehavior` | `match` | `eCount=3`, `eNextCharge=0`, `passiveReadyAt=0`, `marks={}` |
| `JokerActions._cooldown` | `JokerBehavior.CooldownPacket`, `emitCD` | `match` | 26-byte `S1572` `<IBbQQI` with slot 1 `eCount`/`eNextCharge`, other slots `-1`/`0` |
| `JokerActions.on_spawn` | `JokerBehavior.OnSpawn` | `match` | Clears `untargetable`, registers deadlines, syncs slots, applies `451101`, `451102` |
| `JokerActions._visibility` | `JokerBehavior.updateVis`, `IsUntargetable` | `match` | `HasBuff(451403) && !BuffTypes[32]` |
| `JokerActions.remove_buff` | `JokerBehavior.RemoveBuff` | `match` | Updates visibility on `451403` removal |
| `JokerActions.update` | `JokerBehavior.Update` | `match` | Updates visibility; loops `eNextCharge <= nowMS`, refills up to 3 with `SkillCooldown(8000, -1)` |
| `JokerActions._proc` | `JokerBehavior.proc` | `match` | 250ms ICD, `0.08 * MaxHP` heal, `0.92 * rem` on `eNextCharge` and slots `2, 10`, emits `S1572` for `1, 2, 10` |
| `JokerActions._area` | `JokerBehavior.area` | `match` | Iterates `ActorsInOrder()`, radius `<= 144`, physical damage `power * ratio`, optional `451204`, calls `proc` |
| `JokerActions.on_bullet_hit` | `JokerBehavior.OnBulletHit` | `match` | Template `451301`: `proc`, applies `451302`, creates `jokerMark`, queues `tearStart` at `+500ms` |
| `JokerActions.on_target_death` | `JokerBehavior.OnTargetDeath` | `match` | Removes `marks[victim.ID]` |
| `JokerActions._event` (`joker_box`) | `Cast` slot 1 queued callback | `match` | `RemoveObject(ident, true)` + `area(..., "3.54", slow=true)` at `+1000ms` |
| `JokerActions._event` (`joker_tear_start`, `joker_tear`) | `tearStart`, `tearTick` | `match` | Version/alive/generation/identity checks, applies `345303`, 20ms ticks for 3000ms, `0.36 * power` true periodic damage per 24 dist + `proc` |
| `JokerActions.cast` | `JokerBehavior.Cast` | `diff` | R blink used `emitMoveScene` (`Direction: 0` instead of `8`), breaking `ImmediatePositions`; clone `LastSpeed`/`LastInterval` not synced after `Stats` copy |
| `JokerClone.__init__` | `SpawnSummon` + `jokerCloneBehavior` | `diff` | `LastSpeed`/`LastInterval` initialized from base `TankStats` before `self.Stats` copied |
| `JokerClone.snapshot` | `EncodeSpawnObject` in `Cast` slot 10 | `match` | 35-byte `S1556` `<I + <IIhhiBiIiH` with `451401`, `ceil(HP)`, `ceil(MaxHP)`, `OwnerID` |
| `JokerClone.sync_speed` | *(no Go override hook)* | `diff` | Shared `TankActor.Update` calls `SyncSpeed` unconditionally (see Shared-File Issues) |
| `JokerClone.on_spawn` | `jokerCloneBehavior.OnSpawn` | `match` | Clears `Cooldowns`, queues self `CommitHP(0)` at `+2000ms` |
| `JokerClone.on_damage` | `jokerCloneBehavior.OnDamage` | `match` | Accumulates `HPLoss`, triggers `owner.proc` when `received >= 0.08 * MaxHP` and owner alive/same gen/ICD ready |
| `JokerClone.commit_hp` | `jokerCloneBehavior.CommitHP` | `diff` | Ran explosion in `CommitHP` before `handleDeath` (`self.Alive` still `true`, buffs active) instead of `OnDeath` |
| `JokerClone._event` (`joker_clone_end`) | `jokerCloneBehavior.OnSpawn` closure | `match` | Calls `CommitHP(0)` at `+2000ms` if alive |
| `JokerClone._respawn` | `SpawnSummon` (`IsSummon: true, RespawnDelayMS: -1`) | `match` | Never respawns |
| *(Go interface adapters)* | `HandlesSlot0Cast`, `SetBorrowedMode`, `ReduceENextCharge`, `syncECharge`, `syncCooldownSlots` | `extra-in-go` | Required by Go `arena`, `borrowed_e`, and `guild_combat` contracts |

---

## 2. Go-vs-Python Findings

### High
1. **`jokerCloneBehavior.CommitHP` explodes before `handleDeath` completes** (`server-go/internal/domain/tanks/joker.go:435-445`):
   - In Python `JokerClone.commit_hp` (`joker_actions.py:287-301`), `super().commit_hp(hp, now)` executes first (setting `self.hp = 0` so `self.alive == False`, clearing buffs/shields, settling position), and only afterwards emits `451411`, calls `owner._area(...)`, and appends `removed`.
   - In Go `TankActor.CommitHP` (`actor.go:2017-2024`), `t.Behavior.CommitHP(...)` runs **before** `t.handleDeath(...)`. Thus `self.Alive` was still `true` and buffs on the clone were still active while `c.owner.area(...)` executed.
   - Moving the explosion logic to `jokerCloneBehavior.OnDeath` ensures `self.Alive == false`, `self.Position` is settled, and `self.Buffs` are cleared before `area(...)` runs.

### Medium
2. **R (`451401`) blink emits `MoveEvent` with `Direction: 0` instead of `Direction: 8`** (`server-go/internal/domain/tanks/joker.go:387`):
   - Python `combat_protocol.move_event(dest, 0, 5)` always packs `direction = 8`. Both `combat_protocol.immediate_positions` and Go `arena.ImmediatePositions` (`packets.go:1131`) check `kind == 5 && direction == 8 && speed == 0` to convert the `S1564` move into `S1554 NotifyStopMove`.
   - Calling `emitMoveScene(a, self, blinkDest, 0, 5)` (`kit_helpers.go:52-60`) left `Direction: 0`, preventing `ImmediatePositions` from converting Joker's R blink into `S1554`.

### Low
3. **`JokerClone` `LastSpeed`/`LastInterval` not synced after `Stats` copy** (`server-go/internal/domain/tanks/joker.go:355-367`):
   - `a.SpawnSummon` calls `NewTankActor` with unbuffed `cat.TankStats`, initializing `clone.LastSpeed` and `clone.LastInterval` before `joker.go` copies `self.Stats` into `clone.Stats`. If `self.Stats` carries flat crystal/military/skin speed or fire-interval modifiers, `TankActor.Update` -> `SyncSpeed` emits a spurious `S1560` packet on the clone's first tick.

---

## 3. Fixes Applied

1. Moved `jokerCloneBehavior` explosion (`451411` skill event, `c.owner.area(..., "2.7", ...)`, `Removed`) from `CommitHP` to `OnDeath` (guarded by `c.exploded`), ensuring `self.Alive == false` and clone buffs are cleared before AoE damage runs.
2. Emitted `arena.MoveEvent{Owner: uint32(self.ID), X: int16(blinkDest.X), Y: int16(blinkDest.Y), Speed: 0, Direction: 8, Kind: 5}` directly on `a.QueueSceneUpdate().Moves` for R blink so `Direction == 8` matches Python and works with `arena.ImmediatePositions`.
3. Synced `clone.LastSpeed` and `clone.LastInterval` from `clone.Stats` after copying `self.Stats` in R (`451401`) cast.
4. Expanded `server-go/internal/domain/tanks/joker_parity_test.go` with end-to-end `arena.HandleInput` tests (`TestJokerBehaviorCapabilitiesChargeRegenAndCrystalCDR`, `TestJokerBoxSlowProcAndChargeRecharge`, `TestJokerSpaceSoulTearMovementCleanseAndShiftAll`, `TestJokerRCloneBlinkImmediateStopStealthAndOnDeathExplosion`).
5. Verified `gofmt -l` clean and `go build ./internal/domain/tanks` succeeded; `go test -v ./internal/domain/tanks -run "TestJoker"` compiled `joker.go` and `joker_parity_test.go` with zero errors (blocked from linking `tanks_test` only by sibling `ichigo_parity_test.go` mid-edit in the parallel batch).

---

## 4. Shared-File Issues (Deferred to Phase 3)

1. **`server-go/internal/domain/tanks/kit_helpers.go:52-60` (`emitMoveScene`)**: `emitMoveScene` does not set `Direction: 8` on `arena.MoveEvent`, breaking `arena.ImmediatePositions` (`kind == 5 && direction == 8 && speed == 0`) for all callers using `emitMoveScene(..., 0, 5)`.
2. **`server-go/internal/domain/arena/actor.go:3587-3596` (`TankActor.Update`)**: Calls `t.SyncSpeed(a, nowMS)` unconditionally with no behavior opt-out hook, whereas Python `JokerClone.sync_speed` returns `[]`. If `JokerClone` is slowed in Go, `SyncSpeed` emits `S1560`/`S1554`/buff `50353` for the clone.
3. **`server-go/internal/domain/arena/arena.go:570-620` (`Arena.SpawnSummon`)**: Runs `AddActor` -> `Behavior.OnSpawn` before the caller can set `NPCTemplateID`, `MaxHP`, `HP`, or custom `Stats` on the summon actor.

---

## 5. Known Python Bugs (ADR-0005)

1. **`_area` ignores `is_area_targetable()` / `is_untargetable()`** (`joker_actions.py:68-73`): E box (`451201`) and R clone (`451411`) explosions hit untargetable/stealthed enemies within 144px (only `in_stasis()` is blocked inside `damage()`). Ported faithfully in Go.
2. **Space (`451301`) sets `through_walls=True`** (`joker_actions.py:195`): Projectile passes through walls despite XML not specifying wall piercing. Ported faithfully in Go.
3. **`JokerClone.on_damage` single-step proc** (`joker_actions.py:276-285`): Only subtracts one `0.08 * max_hp` step and calls `_proc` once per hit even if `hp_loss >= 0.16 * max_hp` (though `_proc` has a 250ms ICD). Ported faithfully in Go.
4. **`_proc` advances expired slot 2/10 cooldowns to `now`** (`joker_actions.py:62-64`): Unconditionally sets `self.cooldowns[slot] = now + round(max(0, self.cooldowns[slot] - now) * 0.92)` and emits `S1572` for all of `(1, 2, 10)` even when slots are off cooldown. Ported faithfully in Go.

---

## 6. Skill Description vs Python Discrepancies

1. **451101 (豆娃之力)**: `szDesc2` describes stacking "豆娃印记" up to 3 stacks to trigger 15% CDR and 15% heal on the next skill hit, whereas `szDesc` and Python implement flat 8% max-HP heal + 8% remaining-CD reduction per trigger with a 250ms ICD (`BuffTemplate 451101.iCoolTime = 250`), and `451102` is only a static 1-stack marker applied on spawn.
2. **451111 (豆娃印记)**: Defined in `SkillTemplate_table.xml` ("分身释放 / 对全地图的友方玩家") and unused in Python/Go.
3. **451201 (惊喜魔盒)**:
   - XML `iStackCount=5` and `szDesc` say max 5 charges; XML `szDesc2` and Python cap at `3` charges.
   - XML `iSelectRange=96`, whereas Python uses explosion radius `144`.
   - XML `szDesc` states "-75% damage to buildings", which Python does not implement (`_area` deals full `3.54 * iAttack`).
4. **451301 (超级王牌)**: XML `iWidth=48` vs Python `actor_contact` standard radius `36`; Python also passes `through_walls=True` which is not stated in XML.
