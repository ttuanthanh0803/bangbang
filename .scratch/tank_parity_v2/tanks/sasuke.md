# Tank Parity Review: Sasuke (`10000093` / `SasukeActions`)

- **Python Oracle**: `server/domain/actions/sasuke_actions.py`
- **Go Implementation**: `server-go/internal/domain/tanks/sasuke.go`
- **Go Parity Tests**: `server-go/internal/domain/tanks/sasuke_parity_test.go`
- **XML Reference**: `TankBaseTemplate_table.xml` (`10000093`), `SkillTemplate_table.xml` (`368100..368421`), `BuffTemplate_table.xml` (`368101..368415`)

---

## 1. Function Parity Table

| Python (`sasuke_actions.py`) | Go (`sasuke.go`) | Status | Notes |
|---|---|---|---|
| `SasukeActions.__init__` | `NewSasukeBehavior` | `diff` | Missing `blockedAttacks` set; `dots` was also wrongly wiped in `OnSpawn` |
| `SasukeActions._skill` | `SasukeBehavior.skill` | `match` | Exact match (`368301->368310`, `368304->368320`, `368404->368410`) |
| `SasukeActions._cooldown` | `CooldownPacket`, `emitCD` | `diff` | `emitCD` suppressed all calls when `a.ActiveCaster == self`, dropping slot `0` swap packet (`368310`) during Space (`368301`) cast |
| `SasukeActions._resource` | `SasukeBehavior.resource` | `match` | Clamps `[0, 100]`, suppressed in stasis, emits `MP` scene event on change |
| `SasukeActions.on_spawn` | `SasukeBehavior.OnSpawn` | `diff` | Must not clear `dots` on respawn; must clear `blockedAttacks` |
| `SasukeActions._visibility` | `SasukeBehavior.IsUntargetable` | `match` | Dynamic check `HasBuff(368403) && !buffType(32)` matches Python |
| `SasukeActions._ward` | `RemoveBuff` (`368403` branch) | `match` | Grants `wardCount = 3` and `368414` |
| `SasukeActions.remove_buff` | `SasukeBehavior.RemoveBuff` | `match` | Handles `368403->368414`, `368414->ward=0`, `368401->368408`, `368301/368304/368404` cooldown sync |
| `SasukeActions.block_hit` | `SasukeBehavior.BlockHit` | `diff` | (1) Missing `blocked_attacks` deduplication; (2) counter `vector` ignored `a.CurrentFlight`; (3) `SasukeShadow` missing `EncodeSpawnObject` (S1556), stat snapshot, `NPCTemplateID`, and emitted duplicate `Removed` |
| `SasukeActions._speed` | `SasukeBehavior.SpeedOverride` | `match` | Returns `0` while `ready != nil` |
| `SasukeActions.blocked` | `SasukeBehavior.Blocked` | `match` | Blocks while `ready != nil || dash != nil` |
| `SasukeActions.interrupt` | `SasukeBehavior.Interrupt` | `match` | Emits S1583, stops dash, clears `ForcedUntil`, removes `368201`, calls `SyncSpeed` |
| `SasukeActions.on_control` | `SasukeBehavior.OnControl` | `diff` | Should fall back to `buff.EffectType` when `a.Catalog == nil` |
| `SasukeActions.update` | `SasukeBehavior.Update` | `diff` | Missing pruning of `blockedAttacks` against live projectiles |
| `SasukeActions._ignite` | `SasukeBehavior.ignite` | `diff` | `chainEnd` was raw `int64` instead of registered `arena.Deadline` (missed by `ShiftAll`) |
| `SasukeActions._dot_target` | `SasukeBehavior.dotTarget` | `match` | Checks actor alive, generation, deadline, identity in `dots`, and buff version |
| `SasukeActions._dot_hit` | `SasukeBehavior.dotHit` | `diff` | Missing temporary fresh `a.DamageContextID` swap around `self.Damage(...)` |
| `SasukeActions._hit` | `SasukeBehavior.hit` | `match` | Deals energy skill damage then calls `ignite` |
| `SasukeActions.on_bullet_hit` | `SasukeBehavior.OnBulletHit` | `match` | Triggers `ignite(..., form=true)` on `368310` |
| `SasukeActions._event('sasuke_energy')` | `stepEnergy` | `match` | +2 MP every 1000ms while alive & same generation |
| `SasukeActions._event('sasuke_dot')` | `stepDot` | `match` | 4 ticks total (0s, 1s, 2s, 3s) |
| `SasukeActions._event('sasuke_spread')` | `stepSpread` | `diff` | Used `en.IsUntargetable` instead of `!en.IsAreaTargetable`; should check `en.IsNPC || en.NPCTemplateID != 0` |
| `SasukeActions._event('sasuke_ready')` | `Cast` ready callback | `diff` | `368320` arrow art captured outer `dueMS` instead of callback `artMS`; `368320` AoE used `tgt.IsUntargetable` instead of `!tgt.IsAreaTargetable`; `cast.end` not set on ready |
| `SasukeActions._event('sasuke_dash')` | `stepDash` | `match` | 20ms swept contact, 206% energy + ignite + 368203 + optional 368204 + 100% heal + 20 MP |
| `SasukeActions.cast` | `SasukeBehavior.Cast` | `diff` | `368301` AoE used `tgt.IsUntargetable` instead of `!tgt.IsAreaTargetable`; `emitCD(0, true)` suppressed |
| `SasukeShadow` | `sasukeShadowBehavior` | `diff` | Missing S1556 `EncodeSpawnObject`, combat stat snapshot, `NPCTemplateID=368402`, cooldown cleanup; `DurationMS: 3000` + `OnSpawn` timer emitted `Removed` twice |
| *(Pause/Shift)* | `ShiftDeadlines` | `missing-in-go` | Missing `ShiftDeadlines` to shift `blockedAttacks` volley timestamps |

---

## 2. Go-vs-Python Findings

### Critical / High
1. **Missing `blocked_attacks` deduplication in `BlockHit` / `Update` / `OnSpawn` (`sasuke.go:210-265, 309-318`)**:
   - Python tracks `self.blocked_attacks` (keyed by volley/bullet `attack_key` or `damage_context`) and prunes against live `flight` events in `update()` and clears in `on_spawn()`.
   - In Go, without `blockedAttacks`, a multi-pellet basic attack (e.g., shotgun or map-ammo triple shot) or multi-hit synchronous skill either burns multiple charges of `368414` ward on a single attack, or triggers `368401` on pellet 1 and takes full damage on pellet 2+.
2. **`SasukeShadow` missing S1556 spawn packet, stat snapshot, `NPCTemplateID`, and double `Removed` (`sasuke.go:58-72, 230-252`)**:
   - Python calls `shadow.snapshot(now)` (S1556 `EncodeSpawnObject` with template `368402`, `owner=self.id`, `hp=ceil(hp)`, `max_hp=ceil(max_hp)`), copies `self.stats` + snapshotted combat stats (`iAttack`, `iEgAtk`, `iArmor`, `iEgArmor`, `iCentesis`, `iEgCtsis`), sets `npc_template=368402`, clears `cooldowns`, and removes itself once via `commit_hp(D(0), now)` at `+3000ms`.
   - Go used `DurationMS: 3000` in `SpawnSummon` *and* queued `CommitHP(0)` at `+3000ms` (emitting `Removed` twice), never emitted S1556 `EncodeSpawnObject`, left `NPCTemplateID = 0`, and never copied Sasuke's snapshotted combat stats.
3. **`368401` counter `vector` ignores `a.CurrentFlight` (`sasuke.go:216-221`)**:
   - Python uses `flight['start'] -> flight['end']` when `arena.current_flight` is set, falling back to `source.position_at(now) -> pos` only when there is no flight.
   - Go always used `source.PositionAt -> self.PositionAt`, causing wrong R2 blink-behind direction when the attacker moved after firing.
4. **Area skills & spread used `IsUntargetable` instead of `!IsAreaTargetable` (`sasuke.go:408, 577, 616`)**:
   - Python `sasuke_spread`, `sasuke_arrow_hit` (`368320`), and Susanoo AoE (`368301`) call `enemies(self, area=True)`.
   - Go checked `tgt.IsUntargetable` instead of `!tgt.IsAreaTargetable`, missing area-targetable underground/airborne enemies (e.g., Stone God burrow / Doraemon flight).
5. **`emitCD` suppressed slot `0` swap packet during `368301` Space cast (`sasuke.go:123-126, 622`)**:
   - `emitCD` returned early whenever `a.ActiveCaster == self`, suppressing `t.emitCD(a, self, 0, true, nowMS)` inside `368301` Space cast so the client never received the slot 0 swap to `368310`.
6. **`OnSpawn` wiped `t.dots` on respawn (`sasuke.go:155`)**:
   - Python initializes `self.dots = {}` only in `__init__`, not in `on_spawn()`. Wiping `t.dots` on respawn killed active Amaterasu DoTs/spreads still burning on enemies.

### Medium
7. **`ShiftAll` / pause drift on `sasukeChain.end` and `368320` arrow art (`sasuke.go:23, 567-568`)**:
   - `sasukeDot.chainEnd` was a raw `int64` instead of a registered `arena.Deadline`.
   - `368320` arrow art callback (`dueMS+500`) queued `368321`/`368322` expiries using outer `dueMS+1500`/`dueMS+800` instead of `artMS+1000`/`artMS+300`, breaking on `ShiftAll`.
   - Missing `ShiftDeadlines` to shift `beginMS` inside `blockedAttacks` volley keys.
8. **`dotHit` did not swap `a.DamageContextID` (`sasuke.go:372-381`)**:
   - Python swaps `arena.damage_context = (self.id, self._new_id(2))` around `damage(...)` in `_dot_hit` so the immediate DoT tick does not share the triggering skill's `damage_context`.

### Low
9. **`OnControl` catalog fallback (`sasuke.go:303`) & `ready` `cast.end` (`sasuke.go:524`) & `368410` `cnt.end.Active` check (`sasuke.go:490`)**:
   - Minor defensive parity cleanups (`buff.EffectType` fallback when `a.Catalog == nil`, `cast.end.Set(nowMS + dur)`, `cnt.end.Active` check).

---

## 3. Fixes Applied

All fixes below are confined to `server-go/internal/domain/tanks/sasuke.go` and verified in `server-go/internal/domain/tanks/sasuke_parity_test.go`:
1. Added `sasukeBlockKey` + `blockedAttacks` tracking in `BlockHit`, pruning in `Update` via `a.ActiveProjectiles()`, clearing in `OnSpawn`, and timestamp shifting in `ShiftDeadlines`.
2. Updated `BlockHit` counter `vector` to use `a.CurrentFlight.Start -> a.CurrentFlight.End` when `a.CurrentFlight != nil`.
3. Updated `sasukeShadowBehavior` to receive snapshotted `Stats`, `MaxHP`, `HP`, `ownerID`, set `NPCTemplateID = 368402`, clear `Cooldowns`, emit S1556 `EncodeSpawnObject` in `OnSpawn`, and spawn with `DurationMS: 0` so `Removed` is emitted exactly once via `CommitHP(0)` -> `OnDeath`.
4. Replaced `IsUntargetable` with `!IsAreaTargetable` in `stepSpread`, `368320` (`sasuke_arrow_hit`), and `368301` (Susanoo AoE); updated NPC check in `stepSpread` to `en.IsNPC || en.NPCTemplateID != 0`.
5. Fixed `emitCD` guard from `a.ActiveCaster == self` to `a.ActiveCaster == self && a.CurrentSlot == slot && a.DamageContextID != 0` so Space (`368301`) emits slot `0` skill-swap (`368310`).
6. Removed `t.dots` reset from `OnSpawn` (kept in `NewSasukeBehavior` / lazy-init if nil).
7. Replaced raw `chainEnd int64` with `sasukeChain{end arena.Deadline, visited ...}` registered via `a.RegisterDeadline(&chain.end)`, fixed `368320` arrow art expiry scheduling to `artMS+1000` / `artMS+300`, and set `cast.end.Set(nowMS + dur)` on ready casts.
8. Added fresh `a.DamageContextID` swap/restore in `dotHit`.

---

## 4. Shared-File Issues (Deferred to Phase 3)

- `server-go/internal/domain/arena/actor.go:3543` (`executeCast`): emits `t.Behavior.CooldownPacket(a, t, req.Slot, nowMS)` which encodes `1572` (`EncodeCooldown`), whereas Python `cast()` returns `_cooldown(slot, True)` -> `1579` (`EncodeCooldownChg`) for `self.id == 1` on skill slots `1, 2, 10`.
- `server-go/internal/domain/tanks/kit_helpers.go:48` (`emitSkillReadyScene`): hardcodes `Ready: 1`, whereas Python `combat_protocol.skill_event(..., ready=duration)` encodes the windup duration (`100` for E, `50` for Indra's Arrow / R2) in that byte.

---

## 5. Known Python Bugs (ADR-0005)

- In `sasuke_actions.py:235-237` (`_hit`), `_ignite` is called unconditionally after `self.damage(...)`, so Amaterasu applies even if the skill's direct damage was blocked/absorbed (e.g. by a ward or shield), even though skill `[368401]` states "对敌方造成伤害时都会附加天照效果". Ported faithfully in Go (`hit`).
- In `sasuke_actions.py:196, 229`, `dot['generation']` is stored on `dot` and forwarded in `sasuke_spread`, but `_dot_hit` calls `self.damage(...)` without `source_generation=dot['generation']`. Ported faithfully in Go (`dotHit`).

---

## 6. Skill Description vs Python Discrepancies

- **`[368410]` vs `[368401]` / `BuffTemplate` (`368413`, `368414`) / Python**: `[368410]`'s description states "可抵挡2次直接伤害的护盾和移动速度提高40%", whereas `[368401]`, `BuffTemplate_table.xml` (`368414` `iUseNum=3`, `368413` `fEffectValA=0.5`), and Python all use **3 charges** and **50% speed**. Furthermore, Python grants `368414` inside `remove_buff(368403)` (whenever stealth ends—whether via R2 recast, another cast, or 3s natural expiration) rather than inside `368410` itself.
- **`[368421]` (`iSelectRange=144`)**: `SkillTemplate_table.xml` lists `iSelectRange=144`, while Python `SasukeShadow.commit_hp` only emits the visual skill event `368421` and `removed` packet with no area effect.
- **`[368401]` Passive ("造成伤害时") vs `_hit`**: Skill description says Amaterasu triggers on dealing damage, while Python triggers `_ignite` unconditionally on hit in `_hit` (and on `368310` bullet hit in `on_bullet_hit`).
