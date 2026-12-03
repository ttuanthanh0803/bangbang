# Parity Review: Ghost Rider (`tank_ghost`, `10000038`)

- **Python oracle**: `server/domain/actions/ghost_actions.py` (`GhostActions`)
- **Go implementation**: `server-go/internal/domain/tanks/ghost.go` (`GhostBehavior`)
- **Go tests**: `server-go/internal/domain/tanks/ghost_parity_test.go`
- **Cross-file refs**: `server/domain/battle/battle_runtime.py` (`SUPPORTED_TANKS`, `_aquaman_absorbs`, `_water_blocked_flight`), `server/domain/battle/quanvu_hint.py` (`10000038`), `server/domain/bots/bot_ai10.py` (`TANKS`, `LAST_STAND`, `soul`, `choices`)

---

## Function Parity Table

| Python (`GhostActions`) | Go (`GhostBehavior`) | Status | Notes |
|---|---|---|---|
| `__init__` | `NewGhostBehavior` / `GhostBehavior` | `match` | `soul`, `channel`, `passiveReadyAt` initialized to nil / zero |
| `_cooldown` | `CooldownPacket` / `emitCD` | `diff` | `emitCD` passes raw `CooldownEnd(slot)` without `max64(0, ...)` (low) |
| `on_spawn` | `OnSpawn` | `match` | Registers `passiveReadyAt`, syncs slots `{0,1,2,10}`, applies `312101` |
| `blocked` | `Blocked` | `match` | Blocks `attack` when `soul != nil`, and all actions when `channel != nil` |
| `_speed` | `SpeedOverride` | `match` | Returns `0, true` during `channel != nil`; `+50%` in soul form via buff `312121` |
| `cc_immune` | `CCImmune` | `match` | Immune to hard CC and slows during `channel != nil` or `soul != nil` |
| `interrupt` | `Interrupt` | `match` | Clears `channel`, emits `S1583 (312301)`, removes `312331/312341` on self and `312311/312321` on target if source matches, calls `SyncSpeed` |
| `_max_hp_packet` | `clearForm` / `OnBeforeCommitHP` | `match` | Emits `S1560 (attr 3, ceil(MaxHP))` |
| `_clear_form` | `clearForm` | `match` | Clears `soul`, removes `ghostFormBuffs` + `312151..312159`, resets `MaxHP = iHp`, emits `S1560` |
| `commit_hp` | `OnBeforeCommitHP` + `OnDeath` | `match` | First lethal hit (`soul == nil && passiveReadyAt` ready) transforms into soul form (`1.5 * iHp`, cleanses negative CC buffs, applies `ghostFormBuffs`, queues hellfire at `+300ms`). Lethal hit in `soul != nil` clears form and schedules `death_flame` object `312411` at `+410ms` |
| `_ember` | `ember` | `match` | Advances `312151..312159` (`4000ms` duration); on 10th hit revives with `min(MaxHP, HP + 0.5*iHp)` via `CommitHP` and applies `312161` |
| `_flame` | `flame` | `match` | `192px` radius, `2.21 * power` energy + `0.15 * (MaxHP - HP)` true damage; `death=true` scales both by `1 + 0.1 * stacks(312124)`; active hit reduces R CD by `2000ms` and emits `S1572` |
| `_event('hellfire')` | `stepHellfire` | `match` | `300ms` interval, `168px` radius, `0.75 * soul.power` periodic energy damage, applies `312122`; on `HPLoss > 0`, applies `312124` and calls `ember` |
| `_event('death_flame')` | `OnDeath` queued callback | `match` | At `+410ms`, removes object `312411` (`destroyed=true`) and triggers `flame(..., death=true)` if `cur.Generation == df.gen` |
| `_event('judgment')` | `stepJudgment` | `match` | `500ms` interval up to `ch.end` (`2500ms`), checks target alive/generation/distance `<= 264`, deals `1.5 * ch.power` periodic energy damage |
| `on_target_death` | `OnTargetDeath` | `match` | Interrupts `channel` if `channel.targetID == target.ID` |
| `_flight` | `HandleFlight` | `diff` | Missing pre-contact `CheckAbsorbed` (e.g. Aquaman 96px aura when `best == nil`), missing `WaterWallRects` (`_water_blocked_flight`), `MoveEvent.Direction` is `0` instead of `8`, and lacks `max64(1, Finish-Begin)` guard |
| `cast` | `Cast` | `diff` | `MoveEvent.Direction` for Space (`slot == 2`) uses `emitMoveScene` (`Direction: 0` instead of `8`) |
| — | `ShiftDeadlines` | `extra-in-go` | Shifts `t.channel.end` (`passiveReadyAt` registered in `a.Deadlines`) |
| — | `HandlesSlot0Cast` | `extra-in-go` | Prevents `TankActor.executeCast` fallback to generic physical shot on rejected slot 0 |
| — | `IsReady` | `extra-in-go` | Reports `t.channel != nil` for `IsChannelingOrReady` |

---

## Go-vs-Python Findings

### High
1. **`HandleFlight` checks `CheckAbsorbed` only when `best != nil` (`ghost.go:329`)**:
   - Python `battle_runtime.py:574` executes `_aquaman_absorbs` before `_flight`. Because Aquaman's dash absorb radius is `96px` while Ghost's E hook (`312201`) contact radius is `54px`, a hook passing `55..96px` from dashing Aquaman has `best == nil` in Go and skips `a.CheckAbsorbed`, failing to expire the projectile.
2. **`HandleFlight` ignores temporary water walls (`ghost.go:308-369`)**:
   - Python `battle_runtime.py:577-595` runs `_water_blocked_flight` on all `kind == 'bullet'` flights except `352501`, truncating `due` to `wall_due = max(previous, min(finish - 1, previous + floor((due - previous) * hit)))`, allowing hits before the water wall, and expiring the bullet (`ExpiredBullets`) if no hit occurred before the wall. Go `HandleFlight` skips `a.WaterWallRects(nowMS)`, letting `312201` pass through ThuyTinh's water walls.

### Medium
3. **`MoveEvent.Direction` emitted as `0` instead of `8` (`ghost.go:344, 421`)**:
   - Python `combat_protocol.move_event` packs `Direction = 8` (`<IhhhBB`). `kit_helpers.go:emitMoveScene` leaves `Direction: 0`. In `ghost.go`, emitting `arena.MoveEvent` directly with `Direction: 8, Kind: 5` matches Python wire bytes.

### Low
4. **`HandleFlight` total duration denominator lacks `max64(1, ...)` guard (`ghost.go:312`)**:
   - `float64(proj.Finish.AtMS - proj.Begin.AtMS)` could divide by zero if a synthetic projectile had equal `Begin` and `Finish`.
5. **`emitCD` does not clamp `CooldownEnd` with `max64(0, ...)` (`ghost.go:89`)**:
   - Minor consistency difference vs `CooldownPacket`.

---

## Fixes Applied

(To be applied in `server-go/internal/domain/tanks/ghost.go` and verified in `server-go/internal/domain/tanks/ghost_parity_test.go`.)

1. Move `a.CheckAbsorbed(self, proj, start, end, proj.Previous.AtMS, nowMS)` before the target contact loop in `HandleFlight`, expiring the bullet if absorbed.
2. Add `_water_blocked_flight` parity in `HandleFlight`: check `a.WaterWallRects(nowMS)` on `(start, end)`; if hit, compute `wallDue` and truncated `end`, evaluate contacts up to `wallDue`, and expire (`ExpiredBullets`) if no target was hit before the wall.
3. Guard `total := float64(max64(1, proj.Finish.AtMS-proj.Begin.AtMS))` in `HandleFlight`.
4. Emit `arena.MoveEvent{..., Direction: 8, Kind: 5}` directly for E pull and Space channel start (`ghost.go:344, 421`).
5. Clamp `max64(0, self.CooldownEnd(slot))` in `emitCD`.

---

## Shared-File Issues (Deferred to Phase 3)

1. **`server-go/internal/domain/tanks/kit_helpers.go:52` (`emitMoveScene`)**: sets `Direction: 0` instead of `8` (Python `combat_protocol.move_event` always packs `Direction = 8`).
2. **`server-go/internal/domain/bots/profiles_ai01_20.go:391-392, 2465-2466`**: `AICanRecover` and `AIChoices` check `actor.HasBuff(312101, nowMS)` to detect Ghost normal vs soul form, whereas `312101` is Ghost's permanent spawn passive and is never removed on entering soul form (soul form buffs are `312111..312121`).
3. **`server-go/internal/domain/bots/engagement.go:155-160` (`botAI10Soul`)**: checks `actor.HasBuff(312161, nowMS) || actor.HasBuff(312112, nowMS)` — `312112` is unused and `312161` is applied only after reviving from soul form.

---

## Known Python Bugs (ADR-0005)

1. **`ghost_actions.py:222-226` (`_flight`)**: E hook (`312201`) contact loop checks only `target.alive and target.camp != self.camp` and does not filter `target.is_untargetable()` or `target.in_stasis()` (nor does it collide with static walls). An untargetable/stasis enemy in the path intercepts/blows up the hook. Go ports this faithfully.
2. **`ghost_actions.py:270-277` (`cast` slot 2)**: Space (`312301`) target validation does not exclude `npc_template` or `map_object` actors. Go ports this faithfully.
3. **`ghost_actions.py:132-138, 166-172` (`_flame`, `hellfire`)**: R (`312401`/`312411`) and passive hellfire do not check `target.is_area_targetable()`, hitting stealthed/untargetable enemies. Go ports this faithfully.

---

## Skill Description vs Python Discrepancies

1. **Basic Attack `[312100]` 火焰链**:
   - XML `nProperty=1` and `szDesc` state `伤害类型：无 / 普通炮弹，基础属性伤害`.
   - Python (`ghost_actions.py:293-295`) uses `combat_stat('iEgAtk', now)` with `school='energy'`.
2. **Passive `[312101]` / `[312401]` Soul Form HP & Stats**:
   - XML `[312101]` & `[312401]` state soul form has `100%` of Ghost's HP; `[312101]` also describes `1.0s` / `100%` damage / `30%` slow, and `[312411]` describes `0.5s` / `75%` / `30%` slow.
   - Python (`ghost_actions.py:84, 174, 184`) grants `150%` MaxHP/HP (`D('1.5')`), ticks every `300ms` for `75%` energy damage, and applies `312122` (`-50%` speed).
3. **Ember `[312151..312159]` Duration**:
   - XML `[312401]` `szDesc` says `【地狱余烬】效果持续6秒`.
   - `BuffTemplate_table.xml` (`iPersistTime=4000`) and Python (`ghost_actions.py:122`) use `4000ms` (4s).
4. **Soul Form HP Drain Buff `312119`**:
   - `BuffTemplate_table.xml` defines `312119` (`每秒失去5%的生命上限`, `fFixParam=-0.04`, `iCoolTime=500`).
   - Python (`FORM_BUFFS`) does not apply `312119`; soul form has no periodic HP drain.
5. **Space `[312301]` 断罪之瞳 CC Immunity & Defense Buff Text**:
   - `TankBaseTemplate_table.xml` `szKillerTips` says `【空格-断罪之瞳】可使用控制技能打断`, and `BuffTemplate_table.xml` `312331`/`312341` `szBuffDesc` say `物理装甲与能量护盾提高150%`.
   - Python (`ghost_actions.py:41-45`) explicitly grants `cc_immune` during `channel` so Space cannot be interrupted by enemy CC, and `312331`/`312341` `fEffectValA='2'` grants `+200%` (matching `[312301]` `szDesc` `200%`).
