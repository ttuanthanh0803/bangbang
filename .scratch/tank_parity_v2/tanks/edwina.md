# Tank Parity Report: Edwina (`10000066` / `EdwinaActions`)

- **Python Oracle**: `server/domain/actions/edwina_actions.py` (`EdwinaActions`)
- **Go Implementation**: `server-go/internal/domain/tanks/edwina.go` (`EdwinaBehavior`)
- **Go Parity Tests**: `server-go/internal/domain/tanks/edwina_parity_test.go`

## 1. Function Parity Table

| Python (`EdwinaActions`) | Go (`EdwinaBehavior`) | Status | Notes |
|---|---|---|---|
| `__init__` | `NewEdwinaBehavior` / `EdwinaBehavior` | diff | `edwinaSlow.end` used raw `int64` instead of `arena.Deadline`; missing `ShiftDeadlines` |
| `_resource` | `resource` | diff | Checked `self.InStasis(nowMS)` instead of `self.NoelBoxID != 0` |
| `_cooldown` | `CooldownPacket`, `emitCD` | match | `341221` when `slot == 1 && t.channel != nil` |
| `on_spawn` | `OnSpawn` | match | Clears `combatUntil`, sets `MP`, applies `341101..341104`, emits CD, schedules `stepIdle` |
| `on_combat` | `OnCombat`, `OnDamageDealt` | diff | Missing `OnDamageDealt` hook (and `actor.go` omits `OnCombat` on damage dealt) |
| `block_hit` | `BlockHit` | match | Calls `OnCombat` when `amount > 0`, returns `false` |
| `_speed` | `SpeedOverride` | match | Returns `0, true` when `t.ready != nil` |
| `blocked` | `Blocked` | match | Returns `true` when `t.ready != nil`, else `BaseBehavior.Blocked` |
| `reject_buff` | `RejectBuff` | match | Rejects enemy buffs while `t.ready != nil` |
| `cc_immune` | `CCImmune` | match | Returns `true` (including slows) while `t.ready != nil` |
| `(info['damage_immune'])` | `DamageImmune` | match | Returns `true` while `t.ready != nil` |
| `_end_channel` | `endChannel` | diff | Duplicate `S1572` emitted when called from `Cast` (`a.ActiveCaster == self`) |
| `interrupt` | `Interrupt` | match | Only cancels on death (`!self.Alive`); CC preserves E & Space |
| `on_bullet_hit` | `OnBulletHit` | match | Grants +5 MP when `self.Alive && proj.SourceGeneration == self.Generation` |
| `_event` (`edwina_idle`) | `stepIdle` | match | 1000ms loop; `341111`/`341112` + 3% HP + 5 MP when out of combat & idle |
| `_event` (`edwina_aura`) | `stepAura` | diff | Missing `IsAreaTargetable` filter; `edwinaSlow.end` not shifted on `ShiftAll` |
| `_event` (`edwina_guard_heal`) | `Cast` case 10 closure | match | Checks `Alive`, `Generation`, `BuffVersion(341401)`, heals 3% HP + 10 MP |
| `_event` (`edwina_sword`) | `Cast` case 2 closure | diff | Missing `IsAreaTargetable` filter via `edwinaStripEnemies` |
| `_event` (`edwina_field`) | `Cast` case 2 field closure | diff | Missing `IsAreaTargetable` filter via `edwinaStripEnemies` |
| `cast` (slot 0) | `Cast` case 0 + `HandlesSlot0Cast` | match | Energy basic `341100`, rejects `start == dest` / out-of-bounds without fallback |
| `cast` (slot 1) | `Cast` case 1 | match | Toggle off if channeling; if `MP < 10`, sets `cooldown = now` and rejects |
| `cast` (slot 2) | `Cast` case 2 | match | `prepare_displacement`, 500ms ready with `341321` + `ready=1` skill scene |
| `cast` (slot 10) | `Cast` case 10 | diff | `SetMotion` passed `dir=0` instead of `dir=8`, emitting a spurious extra `MoveEvent` |
| (extra in Go) | `ShiftDeadlines` | extra-in-go | Required for `Arena.ShiftAll` to shift `ch.slows` deadlines |
| (extra in Go) | `syncCooldownSlots` | extra-in-go | Ensures `Cooldowns` map has skill IDs populated on spawn |

## 2. Go-vs-Python Findings (by Severity)

### High
1. **Missing `IsAreaTargetable` filter in E aura (`stepAura`) and Space sword/field (`edwinaStripEnemies`)** (`edwina.go:355, 390-401`):
   - Python (`edwina_actions.py:120, 161, 177`) uses `melee_common.enemies(self, area=True)`, which snapshots enemies satisfying `a.alive and a.camp != actor.camp and a.is_area_targetable()`, and evaluates `dist <= 144` / `in_strip` inside the loop.
   - Go omitted `tgt.IsAreaTargetable(a, nowMS)` in both E aura and Space sword/field, causing stealthed (`358902` without true sight), `UntargetableFlag`, and behavior-untargetable enemies to be damaged and debuffed. (Existing `edwina_parity_test.go:90-102` also incorrectly asserted Space field hits stealthed `p2`.)
2. **Missing `OnDamageDealt` -> `OnCombat` trigger** (`edwina.go:140-151`):
   - Python (`tank_actions.py:1231-1232`) invokes `self.on_combat(now)` whenever an actor deals `amount > 0` damage, refreshing `self.combat` (`now + 5000`) and suppressing `edwina_idle` passive regen.
   - Because shared `actor.go` does not call `Behavior.OnCombat` when dealing damage and `EdwinaBehavior` did not implement `OnDamageDealt`, dealing damage did not put Edwina into combat in Go.
3. **`edwinaSlow.end` not shifted on `Arena.ShiftAll` (pause/resume)** (`edwina.go:21-24, 36-41, 366, 382`):
   - `edwinaSlow.end` was stored as a raw `int64` instead of `arena.Deadline`, and `EdwinaBehavior` did not implement `arena.DeadlineShifter`. After `ShiftAll(deltaMS)`, `stepAura` `dueMS` shifted while `ch.slows[key].end` did not, resetting slow stacks prematurely.

### Medium
4. **R (`slot == 10`) `SetMotion` passes `dir=0` instead of `dir=8`, emitting a duplicate `MoveEvent`** (`edwina.go:259`):
   - `TankActor.SetMotion` emits a `MoveEvent` at `startPt` when `dir != 8`, and `edwina.go:274` then calls `emitMoveScene(..., Dest, 600, 3)`. Python (`edwina_actions.py:250, 258`) emits only the single `MoveEvent` at `Dest` with `Direction=8, Kind=3`.
5. **`resource` checked `self.InStasis(nowMS)` instead of `self.NoelBoxID != 0`** (`edwina.go:90`):
   - Python (`edwina_actions.py:20`) checks `getattr(self, 'noel_box', None)`. Non-Noel stasis (e.g., Strange `357402`) does not suppress `_resource` in Python.

### Low
6. **Duplicate `S1572` on manual E cancel** (`edwina.go:189`):
   - Calling `t.emitCD(a, self, 1, false)` unconditionally inside `endChannel` caused `executeCast` (`actor.go:3543`) to emit a second `S1572` when E was manually cancelled via `Cast`.

## 3. Fixes Applied

1. Added `edwinaAreaEnemies` helper filtering `tgt.Alive && tgt.Camp != self.Camp && tgt.IsAreaTargetable(a, nowMS)` in `ActorsInOrder()` order, and checked `Dist <= 144` / `geometry.InStrip` inside `stepAura`, Space sword, and Space field loops.
2. Added `OnDamageDealt` on `EdwinaBehavior` to call `t.OnCombat(a, self, nowMS)` when `out.Result.PotentialDamage != nil && out.Result.PotentialDamage.Sign() > 0`.
3. Changed `edwinaSlow.end` to `arena.Deadline` and implemented `ShiftDeadlines(deltaMS int64)` on `*EdwinaBehavior`.
4. Changed `self.SetMotion(a, origin, endpoint, 600, 0, 3, nowMS)` to pass `dir = 8`.
5. Changed `self.InStasis(nowMS)` to `self.NoelBoxID != 0` in `resource`.
6. Guarded `t.emitCD(a, self, 1, false)` in `endChannel` with `if a.ActiveCaster != self`.
7. Updated `edwina_parity_test.go` to assert Space does NOT hit stealthed `p2` (`358902`), and added comprehensive E2E tests covering E aura/cancel/MP-exhaustion/`ShiftAll` slow stacking, Space windup immunities/non-interruptible CC/field buff `341313` & object expiry, R usable-under-stun/single MoveEvent/projectile block/heal ticks, `OnDamageDealt` suppressing `edwina_idle`, and death/respawn cleanup.

## 4. Shared-File Issues (Deferred to Phase 3)

- `server-go/internal/domain/arena/actor.go` (`TankActor.Damage`): does not call `t.Behavior.OnCombat(a, t, nowMS)` when `amount > 0` (Python `tank_actions.py:1231-1232`). Mitigated locally in `edwina.go` via `OnDamageDealt`, though hits blocked by `BlockHit` or using `ResolvedDamage` still skip `OnDamageDealt` in `actor.go`.
- `server-go/internal/domain/arena/actor.go` (`executeCast`): emits `CooldownPacket` after `Cast` returns `true`, whereas Python emits `_cooldown(1)` (`341201`) before buffs and `_cooldown(1, True)` (`341221`, `S1579` for ID==1) after buffs on E activation.

## 5. Known Python Bugs (ADR-0005)

- `edwina_actions.py:177-190`: Space `edwina_field` ticks continue dealing `0.82 * power` damage and applying `341311`/`341312` to enemies even if Edwina has died and respawned (`self.generation` is only checked for the self-buff `341313` and self-heal/MP). Preserved in Go.
- `edwina_actions.py:238-240`: Attempting to toggle E on with `mp < 10` sets `self.cooldowns[1] = now` (instead of leaving it `0`) and returns `[]`. Preserved in Go.

## 6. Skill Description vs Python Discrepancies

- **Passive energy restore (`341101` vs `341401`/`341112`)**: `SkillTemplate[341401]` `szDesc`, `EffectTemplate[341141]`, and `BuffTemplate[341112]` list **10** energy on basic hit and **10** energy/sec out of combat, while `SkillTemplate[341101]` `szDesc` and Python `edwina_actions.py:82, 105` restore **5** energy on basic hit and **5** energy/sec out of combat.
- **E slow (`341212`)**: `BuffTemplate[341212]` XML has `fEffectValA=-0.25, iStackAdd=-0.05, iStackCount=6` (up to `-50%`), whereas `SkillTemplate[341201]` `szDesc` and Python (`edwina_actions.py:136`, `tank_actions.py:482-483`) apply `-30% * min(2, stacks)` (up to `-60%` at 2 stacks).
- **Space field tick rate (`341311`, `341314`, `341315`)**: `BuffTemplate[341311]` XML specifies `iPersistTime=550, iCoolTime=550`, whereas Python `edwina_field` ticks `0.82 * power` every **500ms** (12 ticks over 6000ms). `BuffTemplate[341314]`/`[341315]` specify 1.5% HP and 7.5 MP every 500ms, whereas Python (`edwina_actions.py:198-201`) heals 3% HP and restores 15 MP every 1000ms directly without applying `341314`/`341315`.
