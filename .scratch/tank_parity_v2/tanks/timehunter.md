# Parity Report: `timehunter` (10000050 / `TimeHunterActions`)

- **Python oracle**: `server/domain/actions/timehunter_actions.py`
- **Go implementation**: `server-go/internal/domain/tanks/timehunter.go`
- **Go parity tests**: `server-go/internal/domain/tanks/timehunter_parity_test.go`
- **Bot & Runtime references checked**: `server/domain/battle/battle_runtime.py` (`SUPPORTED_TANKS`), `server/domain/battle/tank_actions.py`, `server/domain/battle/combat_protocol.py`, `server/domain/battle/melee_common.py`, `server/domain/bots/bot_ai16.py`, `server/domain/bots/bot_teamwork.py`, `server/adapters/persistence/battle_persistence.py`, `data/xmlpack/TankBaseTemplate_table.xml`, `data/xmlpack/SkillTemplate_table.xml`, `data/xmlpack/BuffTemplate_table.xml`.

---

## Function Parity Table

| Python (`TimeHunterActions`) | Go (`TimeHunterBehavior`) | Status | Notes |
|---|---|---|---|
| `SLOTS` | `timeHunterSlots` | `match` | `{0: 325100, 1: 325201, 2: 325601, 10: 325501}` |
| `__init__` | `TimeHunterBehavior` / `NewTimeHunterBehavior` | `match` | `rewind`, `worm`, `ready`, `channel`, `passiveReadyAt` |
| `_cooldown(slot, changed)` | `CooldownPacket` / `emitCD` | `match` | Overrides slot 10 to `325701`, `end=worm.begin+300` while `!worm.used && HasBuff(325502)`; emits `1579` when `changed && id == 1`, `1572` otherwise |
| `on_spawn(now)` | `OnSpawn` | `match` | Registers `passiveReadyAt`, applies `325401`, emits `emitCD(10, true)` |
| `_speed(now)` | `SpeedOverride` | `match` | Returns `0` while `ready != nil \|\| channel != nil` |
| `blocked(action, now)` | `Blocked` | `match` | Blocks while `ready != nil \|\| channel != nil` |
| `reject_buff(row, source, now)` | `RejectBuff` | `match` | Rejects enemy `nEffectType == 35` or `66` with `fEffectValB & 30 != 0` while `rewind != nil && now < rewind.begin + 2000` |
| `_silenced(now)` | `silenced` | `match` | Checks active `nEffectType in (35, 66)` with `buff_sources != self.ID` and `mask == 0 \|\| (mask & 30) != 0` |
| `_end_rewind(now)` | `endRewind` | `match` | Clears `rewind`, removes object `cast.id`, removes buffs `325201, 325202, 325211, 325212, 325213` |
| `interrupt(now)` | `Interrupt` | `diff` | Calls `emitMoveScene` which leaves `MoveEvent.Direction = 0` instead of `8`, breaking `ImmediatePositions` (`S1554`) |
| `update(now)` | `Update` | `match` | Cancels rewind on silence at `now >= begin+2000`; interrupts `ready`/`channel` on silence |
| `on_basic_damage(source, hit, now)` | `OnBasicDamage` | `match` | 1000ms CD (`passiveReadyAt`), applies `325412`, deals `1.5 * iEgAtk` energy damage in 192px + applies `325413` |
| `_pulse(cast, index, now)` | `pulse` | `diff` | Calls `emitMoveScene` with `Direction = 0` instead of `8` for `kind=1` pull |
| `_event('time_rewind_phase')` | `Cast` case 1 `+2000ms` | `match` | Checks `t.rewind == rw && Alive`, cancels on silence, applies `325213` |
| `_event('time_rewind')` | `Cast` case 1 `+3500ms` | `diff` | Calls `emitMoveScene` with `Direction = 0` instead of `8` (`S1554` not generated); `rw.hp` aliases `self.HP` pointer |
| `_event('time_worm_form')` | `Cast` case 10 `+300ms` | `diff` | Uses `AddObjectWithType` (35B, `hp=0, maxHP=0, buffCount=0`) instead of Python's 61B `S1556` (`hp=1, maxHP=1`, 2 buffs `325511` + `325512`) |
| `_event('time_worm_slot')` | `Cast` case 10 `+3500ms` | `match` | Marks `worm.used = true`, removes `325502`, emits `emitCD(10, true)` + `emitCD(10, false)` |
| `_event('time_worm_end')` | `Cast` case 10 `+3800ms` | `diff` | `RemoveObject(worm.npc, true)` becomes a no-op once `worm.npc` is spawned via `EncodeSpawnObject`; must append `worm.npc` to `SceneUpdate.Removed` |
| `_event('time_warp')` | `Cast` warp `+50ms` | `diff` | Calls `emitMoveScene` with `Direction = 0` instead of `8` (`S1554` not generated) |
| `_event('time_channel')` | `stepChannel` | `match` | Checks `(ready \|\| channel) == cast && Alive`, interrupts on silence or buff type 30, emits `325601` at index 0, pulses `0..10` every 300ms, ends at index 10 |
| `cast(slot, start, dest, target_id, now)` | `Cast` | `diff` | `rw.hp` stores `self.HP` directly without cloning `*apd.Decimal` |
| — | `HandlesSlot0Cast`, `IsReady`, `IsChanneling` | `extra-in-go` | Required Go `arena.TankBehavior` / `TankActor` capability hooks |

---

## Go-vs-Python Findings

### High

1. **`MoveEvent.Direction` is `0` instead of `8` via `kit_helpers.go:emitMoveScene`** (`timehunter.go:186, 272, 327, 387`)
   - Python `combat_protocol.move_event` always sets `direction = 8` (`<IhhhBB`).
   - `arena.ImmediatePositions` (`packets.go:1103`) and `combat_protocol.immediate_positions` only convert `MoveEvent{Kind: 5, Direction: 8, Speed: 0}` to `MsgSBattleStopMove` (`S1554`).
   - Using `emitMoveScene` leaves `Direction: 0`, so E rewind (`time_rewind`), R warp (`time_warp`), and Space pull interrupt (`Interrupt`) never produce `S1554 NotifyStopMove`, and Space pull `kind=1` emits wrong `Direction = 0`.

### Medium

2. **`time_worm_form` (`325511` NPC spawn) emits 35B `S1556` instead of 61B `S1556` with `hp=1, maxHP=1` and buffs `[325511, 325512]`** (`timehunter.go:404, 418`)
   - Python (`timehunter_actions.py:201-217`) allocates `ObjectTypeRobo (5)`, sets `hp=1`, `max_hp=1`, `buff_count=2`, and appends `<IIBI` entries for buff `325511` (`buff_shikong_r02.swf`) and `325512` (`传送印记`) using `ObjectTypeBuff (6)` IDs and `owner = self.id`.
   - Go currently calls `ar.AddObjectWithType(5, 325511, ...)`, which omits `hp=1, maxHP=1` and the 2 buff entries (35 bytes instead of 61 bytes).
   - When fixing `time_worm_form` to emit the 61-byte `S1556` directly via `EncodeSpawnObject`, `worm.npc` is not stored in `ar.objects`, so `time_worm_end` must append `worm.npc` to `ar.QueueSceneUpdate().Removed` (instead of `ar.RemoveObject(worm.npc, true)`, which would no-op).

### Low

3. **`thRewind.hp` aliases `self.HP` pointer** (`timehunter.go:355`)
   - Cloning `self.HP` (`new(apd.Decimal).Set(self.HP)`) ensures snapshot immutability matching Python `Decimal`.

---

## Fixes Applied

1. Added `emitTHMoveScene` in `server-go/internal/domain/tanks/timehunter.go` setting `Direction: 8` on `arena.MoveEvent`, replacing all 4 `emitMoveScene` calls (`Interrupt`, `pulse`, `time_warp`, `time_rewind`).
2. Updated the `+300ms` `time_worm_form` callback in `timehunter.go` to construct and emit the 61-byte `S1556` packet (`hp=1`, `maxHP=1`, `buffCount=2` with `325511` and `325512` using `ObjectTypeBuff` IDs and `owner = cur.ID`), and updated `+3800ms` `time_worm_end` to append `worm.npc` to `ar.QueueSceneUpdate().Removed`.
3. Cloned `self.HP` into `thRewind.hp` on slot 1 cast.
4. Expanded `server-go/internal/domain/tanks/timehunter_parity_test.go` with full end-to-end `arena.HandleInput` + `arena.ImmediatePositions` + `ar.ShiftAll` regression tests covering:
   - Passive (`325401`) on basic damage + 1000ms CD + `ShiftAll`
   - E (`325201`) rewind: first 2s silence rejection, post-2s silence interruption, HP+position restoration + `S1554 NotifyStopMove`
   - R (`325501`) wormhole: `+300ms` 61-byte `S1556` (`hp=1, maxHP=1`, buffs `325511` & `325512`), `325701` recast warp + `S1554` + cooldown override `325701`, and `+3800ms` `Removed` + `3.24 * iEgAtk` explosion + `325522` slow
   - Space (`325601`) channel: 200ms windup, `index 0..10` pulses, distance-scaled `iEgAtk * (1.26 - 0.63*d/264)` energy damage, `kind=1` `Direction=8` pull, silence/death interrupt cleanup + `S1554`, and `ShiftAll` pause/resume parity.

---

## Shared-File Issues (Deferred to Phase 3)

- `server-go/internal/domain/tanks/kit_helpers.go:52-60`: `emitMoveScene` constructs `arena.MoveEvent` without `Direction: 8` (defaults to `0`), unlike Python `combat_protocol.move_event` which hardcodes `direction = 8`. Because `arena.ImmediatePositions` requires `Direction == 8 && Kind == 5 && Speed == 0`, any tank calling `emitMoveScene` for `Kind: 5` stops fails to emit `S1554 NotifyStopMove`.

---

## Known Python Bugs (ADR-0005)

- None identified in `timehunter_actions.py`; any apparent oddities (such as `worm` continuing to `+300ms` form / `+3800ms` explode if TimeHunter dies after casting R, or `time_worm_slot` firing at `now+3500` while `time_worm_end` fires at `now+3800`) are intentional oracle behavior and faithfully preserved in Go.

---

## Skill Description vs Python Discrepancies

1. **`[325101]` 时空屏障 / `[325112]` / `[325113]`**: Present in `SkillTemplate_table.xml` and `BuffTemplate_table.xml` (describing a 30s-CD fatal-damage shield + knockback + wall-collision stun), but unused by `TimeHunterActions`. `TankBaseTemplate_table.xml` (`10000050`) assigns `nSkill3 = 325401` (时空涟漪), matching Python.
2. **`[325301]` 时空黑洞**: Present in `SkillTemplate_table.xml` and referenced in `TankBaseTemplate_table.xml` `szKillerTips`/`szOpposeIllustrate`, but unused by `TimeHunterActions`. `TankBaseTemplate_table.xml` assigns `nSkill2 = 325601` (时空漩涡), matching Python.
3. **`[325201]` 时光倒流 `szDesc2`**: `szDesc2` says "2.5秒后回到被标记时的位置与血量", whereas `szDesc` and Python both use `3.5s` (`2000ms` + `1500ms` = `3500ms`).
4. **`[325401]` 时空涟漪 vs `[325501]` 时空虫洞 passive description**:
   - `325401` `szDesc` mentions 150% energy damage and 1s CD (omitting the 25% 1s slow `325413` that Python and `BuffTemplate` apply); `szDesc2` says "taking damage" (omitting "basic attack").
   - `325501` `szDesc` includes a "Passive effect" with a `0.5s` CD + 25% slow, whereas Python uses `325401` with a `1000ms` (1.0s) CD (`passive_ready_at = now + 1000`).
5. **`[325501]` 时空虫洞 recast window**: `szDesc` states the wormhole exists for `3.5s` after `0.3s` prep (`3800ms` total) and can be warped to within `3.5s`; in Python, `time_worm_slot` expires the recast window (`325502`) at `now + 3500ms` (3.2s after `time_worm_form` at `now + 300ms`), while `time_worm_end` detonates at `now + 3800ms`.
