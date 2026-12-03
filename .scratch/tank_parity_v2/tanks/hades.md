# Parity Review Report: `hades` (`10000092` / `HadesActions`)

- **Tank**: Hades (`tank_hades`, `TankID=10000092`)
- **Python Oracle**: `server/domain/actions/hades_actions.py` (plus `server/domain/battle/tank_actions.py`, `server/domain/battle/melee_common.py`, `server/domain/bots/bot_ai12.py`)
- **Go Implementation**: `server-go/internal/domain/tanks/hades.go`
- **Go Tests**: `server-go/internal/domain/tanks/hades_parity_test.go`

---

## Function Parity Table

| Python (`HadesActions`) | Go (`HadesBehavior`) | Status | Notes |
|---|---|---|---|
| `SLOTS` / `__init__` | `hadesSlots` / `NewHadesBehavior` | `diff` | `eBanks` used `[2]int64` instead of registered `[2]arena.Deadline` (breaks `ShiftAll`). |
| `_skill(slot, now)` | `skill(slot, self, nowMS)` | `match` | Matches Judge vs Reaper (367110/367120/367130/367140, 367601, 367301, 367501). |
| `_cooldown(slot, changed)` | `CooldownPacket` + `emitCD` | `match` | `S1579` when `changed && id==1`, else `S1572`; `CooldownPacket` overrides slot skill IDs. |
| `attr_bonus(attributes, now)` | `AttrBonus(a, self, attr, nowMS)` | `match` | Negates `367603` (+1.5 attr 10) when `!melee`. |
| `on_spawn(now)` | `OnSpawn(a, self, nowMS)` | `diff` | `syncCooldownSlots` used random map iteration and skipped resetting non-zero `SkillID` on respawn; did not register `eBanks` deadlines. |
| `blocked(action, now)` | `Blocked(a, self, action, nowMS)` | `match` | Returns true when `ready != nil \|\| vanish != nil \|\| BaseBehavior.Blocked`. |
| `cc_immune(now, slow=False)` | `CCImmune(a, self, slow, nowMS)` | `match` | Returns true while `vanish != nil`. |
| `reject_buff(row, source, now)` | `RejectBuff(a, self, spec, nowMS)` | `match` | Rejects enemy-sourced buffs while `vanish != nil`. |
| `_speed(now)` | `SpeedOverride(a, self, nowMS)` | `match` | Overrides speed to `0` while `ready != nil \|\| vanish != nil`. |
| `remove_buff(template, now)` | `RemoveBuff(a, self, buff, nowMS)` | `match` | Re-emits slot 0 changed CD when `367113`, `367124`, or `367602` is removed while alive. |
| `_switch(now)` | `switchForm(a, self, nowMS)` | `diff` | Reads/writes raw `int64` `eBanks` instead of `arena.Deadline`. |
| `on_bullet_hit(flight, target, now)` | `OnBulletHit(...)` | `match` | Applies `367102` and reduces remaining slot 10 CD by 15% (`pycompat.Round(rem * 0.85)`) when `367100` hits. |
| `_return(now)` | `endReturn(a, self, nowMS)` | `match` | Clears `ready`/`vanish`, removes `367303`, syncs speed. |
| `interrupt(now)` | `Interrupt(a, self, reason, nowMS)` | `match` | Calls `endReturn` only when `!self.Alive`. |
| `_domain(cast, now)` | `stepDomain(a, ownerID, cast, nowMS)` | `diff` | `SetMotion` passed `dir=0` (emitted duplicate `MoveEvent` at `origin`) and `emitMoveScene` used `Direction: 0` instead of `8`. |
| `_event('hades_vanish')` | `Cast` slot 2 `Queue(nowMS+10)` | `match` | Sets `vanish`, untargetable/damage_immune, spawns `367302` (`1000ms`), applies `367303`, queues `hades_arrive`. |
| `_event('hades_arrive')` | `Cast` slot 2 `Queue(dueMS+1000)` | `diff` | Used `emitMoveScene` (`Direction: 0`) and pre-filtered `264` radius before AoE loop instead of per-target distance check inside loop. |
| `cast(...)` (slots 0, 1, 2, 10) | `Cast(...)` + `HandlesSlot0Cast` | `match` | Guards, CDs, skill scenes, ranged `Shoot`, melee cone `168/180`, melee E `192` + `367602/367603`, ranged E `480/45` + `367202..367206`. |
| — | `IsReady()` | `extra-in-go` | Implements `IsChannelingOrReady()` capability for `ready != nil`. |
| — | `IsUntargetable` / `DamageImmune` | `match` | Models Python `self.info['untargetable']` / `self.info['damage_immune']` while `vanish != nil`. |

---

## Go-vs-Python Findings

1. **[High] Unregistered `eBanks [2]int64` breaks `ShiftAll` pause/resume** (`hades.go:32, 115, 167, 173, 432`):
   `eBanks` stores absolute millisecond timestamps for the two independent E cooldown banks (Judge `367201` and Reaper `367601`), but used raw `int64` instead of `arena.Deadline` registered with `a.RegisterDeadline`. Because the field name does not match `ValidateNoUnregisteredTimeFields` suffixes, it passed validation silently, and `a.ShiftAll(deltaMS)` fails to shift `eBanks`. Switching forms after a pause/resume restores an unshifted timestamp.
2. **[High] `stepDomain` emits duplicate `MoveEvent` with `Direction: 0` instead of single `Direction: 8`** (`hades.go:244-248, 342`):
   `tgt.SetMotion(a, origin, end, spd, 0, 1, nowMS)` passed `dir = 0` (`!= 8`), causing `SetMotion` (`actor.go:645`) to emit a `MoveEvent` at `origin` with `Direction: 0`, and then `emitMoveScene` emitted a second `MoveEvent` at `Dest` with `Direction: 0`. Python (`hades_actions.py:133-137`) emits a single `move_event(target.motion[1], speed, 1, target.id)` with `Direction: 8`. Likewise, `hades_arrive` (`hades.go:342`) emitted `Direction: 0` via `emitMoveScene` instead of `Direction: 8`.
3. **[Medium] `hades_arrive` AoE loop pre-filters `264` radius before iterating** (`hades.go:344`):
   `areaEnemyTargets(a2, c2, ptFromInt(pos), 264, aMS)` filters distance before any `dealSchoolDamage` side effects can move subsequent targets, whereas Python (`hades_actions.py:171-172`) snapshots `enemies(self, area=True)` and checks `math.dist(pos, enemy.position_at(now)) <= 264` inside the loop.
4. **[Medium] `syncCooldownSlots` uses random map iteration and skips resetting `SkillID` on respawn** (`hades.go:86-98`):
   Iterating `hadesSlots` in map order is non-deterministic, and checking `else if cs.SkillID == 0` leaves melee skill IDs (`367110..367140`, `367501`) in `self.Cooldowns` after respawning in Judge form (`melee = false`).
5. **[Low] Unused `math` import and `var _ = math.Abs`** (`hades.go:4, 444`):
   Dead dummy reference that can be removed cleanly.

---

## Fixes Applied

1. Changed `eBanks` to `[2]arena.Deadline`, registered `&t.eBanks[0], &t.eBanks[1]` in `OnSpawn`, and updated `OnSpawn`, `switchForm`, and `Cast` (slot 1) to use `.Set`/`.Clear`/`.Active`/`.AtMS`.
2. In `stepDomain`, passed `dir = 8` to `tgt.SetMotion` and emitted a single `arena.MoveEvent` with `Direction: 8`; in `hades_arrive`, emitted `arena.MoveEvent` with `Direction: 8` directly.
3. In `hades_arrive`, passed `-1` to `areaEnemyTargets` and checked `geometry.Dist(ptFromInt(pos), en.PositionAt(aMS)) <= 264` inside the loop.
4. In `syncCooldownSlots`, iterated `[]int{0, 1, 2, 10}` deterministically and always reset `cs.SkillID = hadesSlots[slot]`.
5. Removed unused `math` import and `var _ = math.Abs`.
6. Expanded `hades_parity_test.go` with `TestHadesRangedBasicAndEBankShiftAllLifecycle`, `TestHadesMeleeScythesAndMeleeEBehavior`, and `TestHadesSpaceDescentDomainFearEscapeAndDeathRespawn` (all 4 `TestHades*` tests pass).

---

## Shared-File Issues (Deferred to Phase 3)

1. **`server-go/internal/domain/bots/profiles.go` & `profiles_ai01_20.go`**:
   - `BasicRange` (`profiles.go:178`) lacks `case 10000092` (Python `bot_ai12.basic_range`: `168` in melee form `367401`).
   - `DesiredRange` (`profiles.go:260`) lacks `case 10000092` (Python `bot_ai12.desired_range`: `120` in melee form, `330` in ranged form).
   - `aiChoices` (`profiles_ai01_20.go:2629`) lacks the `melee` branch and `supportChoices` lacks the `10000092` melee low-HP/recovering switch back to Judge form (`bot_ai12.py:83-84, 158-163`).
2. **`server-go/internal/domain/tanks/kit_helpers.go`**:
   - `emitMoveScene` (`kit_helpers.go:52`) leaves `MoveEvent.Direction` as `0` instead of `8` (Python `combat_protocol.move_event` uses `8`).
3. **`server-go/internal/domain/arena/actor.go`**:
   - `Respawn` (`actor.go:2107`) does not emit `S1572` for all slots prior to `OnSpawn` (Python `tank_actions._respawn:1436`).

---

## Known Python Bugs (ADR-0005)

1. **Duplicate slot-0 cooldown packet on alternating melee basics** (`hades_actions.py:66-70, 277-284, 290`): When removing `367113`/`367124` on every second melee basic, `remove_buff` emits `_cooldown(0, True)`, then `cast` emits `_cooldown(0, True)` again, and finally `_cooldown(0)`. Preserved in Go.
2. **Domain persists across Hades's death/respawn** (`hades_actions.py:103-145, 183`): `on_spawn` does not clear `self.domains` and `_domain` only checks `self.alive and self.generation == cast['generation']` for granting `367310`, continuing to fear/stun enemies until `cast['end']`. Preserved in Go.
3. **Reaper -> Judge R (`367501`) applies 3s buffs (`367405..367407`), not 4s** (`hades_actions.py:81`): Both switch directions apply `367405..367407` with default 3000ms duration. Preserved in Go.
4. **Melee E (`367601`) requires HP loss (`include_shield=False`), not shield absorption, to trigger `367602/367603`** (`hades_actions.py:265-272, 287`). Preserved in Go.

---

## Skill Description vs Python Discrepancies

1. **`[367101]` Passive (`szDesc`)**: Claims basic attacks increase own attack speed (`普攻会提高自身攻击速度`). In Python, Hades has no passive AS stack on basics; only melee E (`367601`) grants `+150%` AS (`367603`) for 5s upon dealing HP loss.
2. **`[367201]` Judge E (`szDesc` vs `szDesc2` vs Python)**: `szDesc` says 50% decaying slow lasts 5s while `szDesc2` says 2s; Python applies `367202` (slow) for `2000ms` and `367203..367206` (+50% melee basic damage mark) for `5000ms`. `szDesc` also claims 50% reduced damage to buildings, which Python does not apply (buildings use map object `skill_damage_multiplier`).
3. **`[367401]` Judge R (`szDesc`)**: Claims melee scythes deal 50% reduced damage to buildings (`镰刀对建筑造成伤害衰减50%`), which Python does not implement (melee basics use `basic=True`, bypassing `skill_damage_multiplier`). Also states basic hits reduce R CD by 15%; Python reduces *remaining* CD (`round(max(0, end - now) * 0.85)`).
4. **`[367501]` Reaper R (`szDesc`)**: Claims switching back to Judge form grants movement speed / CC reduction / damage reduction for **4 seconds** (`持续4秒`); Python applies `367405..367407` for **3 seconds** (`3000ms`) in both directions.
5. **`[367601]` Reaper E (`szDesc`)**: Claims 50% reduced damage to buildings; Python applies no special 50% building attenuation beyond `skill_damage_multiplier`.
