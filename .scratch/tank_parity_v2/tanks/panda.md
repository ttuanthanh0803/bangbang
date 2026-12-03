# Tank Parity Review: panda (`10000003`, `PandaActions`)

- **Tank Key**: `tank_panda`
- **Tank ID**: `10000003` (`Panda` / 阿宝)
- **Python Oracle**: [`server/domain/actions/panda_actions.py`](file:///opt/project/BangBang_Offline/server/domain/actions/panda_actions.py)
- **Go Implementation**: [`server-go/internal/domain/tanks/panda.go`](file:///opt/project/BangBang_Offline/server-go/internal/domain/tanks/panda.go)
- **Go Tests**: [`server-go/internal/domain/tanks/panda_parity_test.go`](file:///opt/project/BangBang_Offline/server-go/internal/domain/tanks/panda_parity_test.go)
- **Cross-Repo References**:
  - [`server/domain/actions/registry.py`](file:///opt/project/BangBang_Offline/server/domain/actions/registry.py#L11) (`10000003 -> PandaActions`)
  - [`server/domain/battle/battle_runtime.py`](file:///opt/project/BangBang_Offline/server/domain/battle/battle_runtime.py#L30) (`SUPPORTED_TANKS`)
  - [`server/adapters/persistence/battle_persistence.py`](file:///opt/project/BangBang_Offline/server/adapters/persistence/battle_persistence.py#L812) (reconnect snapshot fallback for slot 2 ready target)
  - [`server/domain/bots/bot_ai01.py`](file:///opt/project/BangBang_Offline/server/domain/bots/bot_ai01.py#L7) & `bot_ai.py` / `bot_teamwork.py` / `bot_elite.py`

## Function Parity Table

| Python Function | Go Function | Status | Notes |
|---|---|---|---|
| `SLOTS`, `__init__` | `pandaSlots`, `NewPandaBehavior`, `OnSpawn` | `diff` | Fallback defaults (`iReadyTime` 200 vs 100, `iCoolTime` 6000 vs 8000 for slot 1, `iRange` 480 vs 336) differ when catalog is nil. |
| `_cooldown` | `CooldownPacket`, `emitCD` | `diff` | `emitCD` suppresses packet whenever `a.ActiveCaster == self`, even if `a.CurrentSlot != slot`. |
| `blocked` | `Blocked` | `match` | Checks `BaseBehavior.Blocked || t.ready != nil`. |
| `interrupt` | `Interrupt` | `diff` | Calls `emitCD(a, self, 2)` which could be suppressed if `ActiveCaster == self && CurrentSlot != 2`. |
| `on_death` | `OnDeath` | `match` | Clears `ready`, `aura`, `roll`. |
| `on_bullet_hit` | `OnBulletHit` | `match` | Heals `MaxHP * 0.01` on `301100` hit when alive and `SourceGeneration == Generation`. |
| `on_damage` | `OnDamage` | `diff` | Missing nil guard on `hit.Result.PotentialDamage` / `opts.AttackerAP` (safe under normal `Damage`, good defensive parity). |
| `_cleanse` | `cleanse` | `match` | Removes buffs with `iAspect == "-1"` or `nEffectType in (30, 36)` in insertion order. |
| `_targets` | inline in `Cast` / `stepRoll` | `diff` | Go filters targets per iteration instead of snapshotting `_targets(now, ...)` before the loop. |
| `_space_target` | `spaceTarget` | `diff` | Fallback range `480` instead of XML `336` when catalog/row missing. |
| `_pull` | `pullTarget` | `diff` | Uses mutating `target.StopPosition` instead of pure query `target.PeekStopPosition`, and `emitMoveScene` (`Direction: 0` instead of `8`). |
| `_event('prepared')` | `Cast` queued callback | `diff` | Slot 2 invalid-target branch emits `1572` before `1583` (Python emits `1583` then `1572`); slot 2 move uses `emitMoveScene` (`Direction: 0` instead of `8`); E AoE evaluates target filter lazily instead of upfront snapshot. |
| `_event('aura_tick', 'aura_end')` | `Cast` queued callbacks | `diff` | `aura_tick` evaluates target filter lazily instead of upfront snapshot. |
| `_event('roll_tick')` | `stepRoll` | `diff` | Evaluates target filter lazily instead of upfront snapshot. |
| `cast` | `Cast` | `diff` | **Critical**: checks `t.BaseBehavior.Blocked` (always `false`) instead of `self.Blocked` for `slot != 1`; slot 10 passes `dir=0` to `SetMotion` causing duplicate `MoveEvent`; `emitMoveScene` emits `Direction: 0` instead of `8`; nil-catalog fallback defaults mismatch XML. |

## Go-vs-Python Findings

### High
1. **`Cast` CC/Stasis guard broken (`panda.go:199`)**: `t.BaseBehavior.Blocked(a, self, "attack", nowMS)` calls `BaseBehavior.Blocked` which unconditionally returns `false`. Unlike `MsgCBattleAttack` (510), `TankActor.HandleInput` for `MsgCBattleSkill` (503) does not check `t.Blocked` before `executeCast`. Consequently, Panda in Go can cast Space (slot 2), R (slot 10), and `ExecuteCast` slot 0 while stunned, charmed, in stasis, or held by Dracula/CaoCao. Python checks `super().blocked('attack', now)` for `slot != 1`. Since `t.ready != nil` is already rejected on line 196, calling `self.Blocked(a, "attack", nowMS)` checks `TankActor.Blocked` without infinite recursion.
2. **`MoveEvent.Direction` is `0` instead of `8` via `emitMoveScene` (`panda.go:190, 261, 323, 362`)**: Python `combat_protocol.move_event` packs `direction=8`. Moreover, `arena.ImmediatePositions` (`packets.go:1131`) requires `kind == 5 && direction == 8 && speed == 0` to convert `MoveEvent` snaps into `S1554` (`StopMove`). Using `kit_helpers.emitMoveScene` leaves `Direction: 0`, breaking wire parity and preventing `ImmediatePositions` from converting Panda's pull/windup/Space-blink snaps into `S1554`.

### Medium
3. **Slot 10 (`301401`) duplicate `MoveEvent` (`panda.go:242`)**: `Cast` passes `dir=0` to `self.SetMotion(a, body, rollDest, 720, 0, 4, nowMS)`, which emits an extra `MoveEvent` at `startPt` (`body`) with `Direction: 0` in addition to the intended `MoveEvent` at `finalDest` (`Direction: 8`, `Kind: 4`). Python `_set_motion` does not emit a `MoveEvent`; passing `dir=8` to `SetMotion` suppresses its internal emission.
4. **Lazy AoE target filtering inside loops (`panda.go:298, 339, 377`)**: E (`prepared` slot 1), Space `aura_tick`, and R `stepRoll` check `IsAreaTargetable` / `PositionAt` per iteration instead of snapshotting `self._targets(now, ...)` before the loop (e.g., via `areaEnemyTargets`), risking re-entrant state changes on target 1 altering target 2's eligibility.
5. **`pullTarget` uses mutating `StopPosition` instead of pure query `PeekStopPosition` (`panda.go:176`)**: Python calls pure query `target.stop_position(now)` before `move_destination`. Calling `target.PeekStopPosition` matches Python without early mutation of `target.Position`/`target.Motion`.
6. **Slot 2 invalid-target packet order reversed (`panda.go:313-315`)**: Python emits `(1583, interrupt)` then `(1572, cooldown)`. Go emitted `emitCD` before `EncodeInterrupt`.

### Low
7. **`emitCD` suppresses cooldown when `ActiveCaster == self` for another slot (`panda.go:86`)**: Guarding `a.ActiveCaster == self && a.CurrentSlot == slot` ensures `Interrupt` on slot 2 is never suppressed if called while `ActiveCaster == self` for another slot.
8. **Nil-catalog fallback constants (`panda.go:157, 216, 273`) & defensive nil checks (`panda.go:131, 150`)**: `spaceTarget` fallback range `480 -> 336`, slot 1 `iCoolTime` fallback `6000 -> 8000`, `iReadyTime` fallback `200 -> 100`, `strings.TrimSpace(row["iAspect"]) == "-1"`, and nil guards on `PotentialDamage`/`AttackerAP` in `OnDamage`.

## Fixes Applied
- Replace `t.BaseBehavior.Blocked` with `self.Blocked` in `Cast` for `slot != 1` (after `t.ready != nil` guard).
- Add local `pandaEmitMoveScene` emitting `Direction: 8` for all Panda `MoveEvent`s (`pullTarget`, slot 10 roll, slot 2 Space teleport, ready windup).
- Pass `dir = 8` to `self.SetMotion` in slot 10 (`301401`) to avoid duplicate `MoveEvent`.
- Snapshot AoE/roll targets upfront via `areaEnemyTargets` before iterating in E (`301201`), Space `aura_tick`, and R `stepRoll`.
- Use `target.PeekStopPosition(a, nowMS)` in `pullTarget`.
- Emit `EncodeInterrupt` before `t.emitCD` in Space invalid-target `prepared` branch.
- Guard `emitCD` with `a.ActiveCaster == self && a.CurrentSlot == slot`.
- Align nil-catalog fallbacks with XML (`iRange=336`, `iReadyTime=100`, slot 1 `iCoolTime=8000`, slot 2 `20000`, slot 10 `6000`) and add defensive nil checks in `OnDamage` and `cleanse`.

## Shared-File Issues (deferred to Phase 3)
1. [`server-go/internal/domain/tanks/kit_helpers.go`](file:///opt/project/BangBang_Offline/server-go/internal/domain/tanks/kit_helpers.go#L52-L60) (`emitMoveScene`): sets `Direction: 0` instead of `Direction: 8` (Python `combat_protocol.py:33` always packs `8`), breaking `arena.ImmediatePositions` (`packets.go:1131`) for any tank calling `emitMoveScene(..., 0, 5)`.
2. [`server/adapters/persistence/battle_persistence.py`](file:///opt/project/BangBang_Offline/server/adapters/persistence/battle_persistence.py#L812): reconnect snapshot for Panda Space ready (`slot == 2`) has a fallback to `actor.enemy.id` if `ready.get('target')` is falsy; verify Go reconnect snapshot parity if applicable.

## Known Python Bugs (ADR-0005)
None identified beyond the XML discrepancies documented below (which are intentional Q09/Q84 or original-port semantics in Python).

## Skill Description vs Python Discrepancies
1. **Passive `301101` (原汤面条)**: XML states *"对非坦克单位只恢复一半生命"* (only half heal on non-tank units). Python (`panda_actions.py:57`, comment `Q09, includes bot tanks`) unconditionally heals full `max_hp * 0.01` on all enemies. Go matches Python.
2. **Space `301301` (迷踪大侠)**:
   - XML states *"瞬移至敌人位置对周围敌人立即造成233%的物理伤害并减速50%持续2秒"* (immediate 233% damage + 50% 2s slow to surrounding enemies). Python (`panda_actions.py:180-182`) deals the initial 233% damage and `301302` slow only to the single selected `target`, followed by 25% AoE ticks every 0.25s. Go matches Python.
   - XML states *"期间所造成伤害值的100%将转化为熊猫侠自身生命(对非坦克单位只恢复一半效果）"* (halved heal on non-tank units). Python (`panda_actions.py:81, 180, 198`) uses `lifesteal=D(1)` (100% on all units). Go matches Python.
   - XML states *"该技能在释放结束后才进入冷却"* (enters cooldown after release ends). Python sets a placeholder cooldown during windup (`now + iReadyTime + 5000 + skill_cooldown(20000, 2)`) and resets cooldown to `now + skill_cooldown(20000, 2)` at `aura_end` (or on interrupt/invalid target). Go matches Python.
3. **R `301401` (野性翻滚)**:
   - XML `szDesc` includes a passive effect (*"被动效果：阿宝普通攻击命中敌人时将恢复自身已失去生命的5%的生命值。对非坦克单位只恢复一半生命"*). Python (`panda_actions.py`) does not implement this passive. Go matches Python.
   - XML `szDesc2` says *"击退"* (knockback), while `szDesc` and `BuffTemplate` `301411`/`301412` say knockup 1s (`nEffectType=30`) + 50% decaying slow 2s (`nEffectType=201`). Python applies `301411` and `301412`. Go matches Python.
