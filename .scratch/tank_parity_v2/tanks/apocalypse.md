# Parity Review Report: Apocalypse (`tank_apocalypse` / `10000072`)

- **Python Oracle**: `server/domain/actions/apocalypse_actions.py` (`ApocalypseActions`)
- **Go Implementation**: `server-go/internal/domain/tanks/apocalypse.go` (`ApocalypseBehavior`)
- **Go Tests**: `server-go/internal/domain/tanks/apocalypse_parity_test.go`
- **Cross-References Checked**: `server/domain/battle/battle_runtime.py`, `server/domain/battle/borrowed_e.py`, `server/domain/battle/borrowed_e_rules.py`, `server/domain/battle/melee_common.py`, `server/domain/battle/tank_actions.py`, `server/domain/bots/bot_ai15.py`, `data/xmlpack/{TankBaseTemplate_table,SkillTemplate_table,BuffTemplate_table,PropsTemplate_table}.xml`

---

## Function Parity Table

| Python (`ApocalypseActions`) | Go (`ApocalypseBehavior`) | Status | Notes |
|---|---|---|---|
| `SLOTS = {0: 346100, 1: 346201, 2: 346301, 10: 346401}` | `apocalypseSlots` | `match` | Exact slot-to-skill map. |
| `__init__` (`ready`, `burst_count`, `passive_ready_at`) | `ApocalypseBehavior` struct | `match` | `passiveReadyAt` uses `arena.Deadline` registered in `OnSpawn`. |
| `_cooldown(slot, changed)` | `CooldownPacket` | `match` | Suppresses in `borrowed` mode; emits `S1572` with raw `CooldownEnd(slot)` (including 0 or expired timestamp, matching Python `props()`). |
| `on_spawn(now)` | `OnSpawn` | `match` | Resets `ready`, `burstCount`, `passiveReadyAt`; applies `346101..346103`; queues `apoc_reload` at `+3000ms` (skipped in `borrowed` mode). |
| `blocked(action, now)` | `Blocked` | `match` | Returns `true` when `ready != nil`; also `IsReady()` exported for portal check. |
| `_speed(now)` | `Speed` | `match` | Returns `0` when `ready != nil`, else `base`. |
| `interrupt(now)` | `Interrupt` | `match` | Emits `S1583` (`EncodeInterrupt`) if `ready != nil`, clears `ready`, calls `SyncSpeed`. |
| `on_control(source, template, now)` | `OnControl` | `match` | Calls `Interrupt` on `nEffectType` in `{30, 35, 66}` (when harmful & control-receiving per `tank_actions.py:688-700`). |
| `on_damage(source, hit, now, ...)` | `OnDamage` | `match` | Checks `!borrowed`, `Alive`, `HPLoss > 0`, `HP < 0.5 * MaxHP`, ICD `passiveReadyAt`; sets `+30000ms` ICD first, cleanses, applies `346112` & `346113` (`30000ms`), restores `10% MaxHP`, queues 5x `4% MaxHP` ticks (`+1000..+5000ms`). |
| `_pellet(flight, target, now)` | `HandleFlight` (`346401` callback) | `diff` | **Fixed**: Go passed `AttackerAP` before `Damage` instead of letting `Damage` evaluate `iAttack` after `CommitHP`/`OnShieldBreak`/`Lifesteal`. |
| `_flight(flight, now)` (`346401` / `346301`) | `HandleFlight` | `diff` | **Fixed**: `346301` AoE loop hoisted `apNow := self.CombatStat(...)` outside the loop instead of letting `Damage` evaluate `iAttack` per target inside the loop. Geometry, `CheckAbsorbed`, `WaterWallRects`, `ProjectileBlockedInArena`, `2.03 + 3.15*ratio`, `AddObject(346302)` + `+2000ms` expire, `120`px AoE, `346303` stun match. |
| `_event('apoc_reload', ...)` | `queueReload` | `match` | Re-queues `+3000ms` and applies `346121` with `Alive` + `Generation` guard. |
| `_event('apoc_heal', ...)` | `OnDamage` heal closure | `match` | Restores `0.04 * MaxHP` if `Alive && Generation == gen`. |
| `_event('apoc_burst', ...)` | `Cast` (`slot == 0`) burst closure | `match` | Fires `346100` (`1.5 * power`, `speedMultiplier=1.5`, `Basic=true`, `Proc=true`) at `+100/+200ms` if `Alive`, same `Generation`, not `Blocked`, not `SkillSealed(0)`. |
| `_event('apoc_cast', ...)` (`slot 1/2/10`) | `Cast` (`slot != 0`) `+100ms` closure | `diff` | **Fixed**: `case 1` (E) hoisted `apNow` outside the AoE loop instead of letting `Damage` evaluate `iAttack` per target. `346131`/`346132` + `burstCount=2` (suppressed when `borrowed`), E `InStrip(480, 72)` + `346203` + `346204`, R `InCone(168, 30)` + `CCImmune` + `PrepareDisplacement` + `+240` `ClipMotion` + `SetMotion(720, 8, 1)` + `ForcedUntil` + 5x `346401`, Space `346301` match. |
| `cast(slot, start, dest, target_id, now)` | `Cast` | `match` | Rejects invalid slot, `Blocked`, `SkillSealed`, `now < cooldown`, `start == dest`; `HandlesSlot0Cast() == true` prevents fallback; slot 0 shoots + consumes `346131`/`346132` or `346121`; slots `1/2/10` cancel motion via `PrepareDisplacement(false, true)`, set `ready`, queue `+100ms`, emit `ready=1` scene, `SyncSpeed`, CD. |

---

## Go-vs-Python Findings

### Medium
1. **AoE / Pellet `AttackerAP` evaluation timing and loop re-entrancy** (`apocalypse.go:165`, `238-245`, `367-374`):
   - **Go**: `346301` (Space AoE) and `346201` (E strip) hoisted `apNow := self.CombatStat(a, "iAttack", nowMS)` before looping over `areaEnemyTargets(...)`, and `346401` (R pellet) evaluated `self.CombatStat(a, "iAttack", nowMS)` before calling `Damage`.
   - **Python**: `apocalypse_actions.py:90, 126, 182` calls `self.damage(...)` without `attacker_ap`, so `TankActions.damage` (`tank_actions.py:1357`) evaluates `self.combat_stat('iAttack', now)` inside `damage()` for each target after `commit_hp`, `on_shield_break`, and `lifesteal`.
   - **Impact**: If an AoE hit on target 1 (or shield break / lifesteal) changes the caster's `iAttack` before target 2's `OnDamage` hook fires, Go would pass stale `AttackerAP`.

### Low
2. **Packet emission order in `Cast` (`slot != 0`)**:
   - **Go**: `PrepareDisplacement(..., false, true)` emits `S1554` stop-move before `SyncSpeed` (`S1558`/`S1554`/`S1560`) and `CooldownPacket` (`S1572`).
   - **Python**: `apocalypse_actions.py:287-294` returns `[scene(ready=1), _cooldown(slot)] + sync_speed(now) + stopped`.
   - **Impact**: Observable actor state is identical; only intra-tick packet ordering differs.

---

## Fixes Applied

- Removed hoisted `apNow` and omitted `AttackerAP` in `arena.DamageOptions` for `346401` pellets, `346301` Space explosion AoE, and `346201` E strip AoE in `server-go/internal/domain/tanks/apocalypse.go`, so `TankActor.Damage` (`actor.go:2785-2787`) computes `t.CombatStat(a, "iAttack", nowMS)` per target at the exact Python lifecycle point.
- Expanded `server-go/internal/domain/tanks/apocalypse_parity_test.go` with regression tests covering:
  - Death during 100ms `ready` windup (emits `S1583`, cancels `apoc_cast`, cleans respawn state).
  - Exact 50% HP and full-shield-absorb (`hp_loss == 0`) do NOT trigger passive `OnDamage`.
  - Same-tick heap ordering (`apoc_reload` continuous refresh of `346121` at `+6000ms` and same-tick `C510` burst + `C503(E)`).
  - Multi-target Space `120`px AoE and independent `2.5 * AP` pellet budgets across multiple enemies.

---

## Shared-File Issues (Deferred to Phase 3)

- `server-go/internal/domain/tanks/factory.go:405` (`piercingStep`): `a.CheckAbsorbed` is called before target contact filtering; Python `_aquaman_absorbs` (`battle_runtime.py:531-541`) checks whether any earlier enemy contact (`h < hit`) exists first. (`AquamanBehavior.AbsorbProjectile` currently checks earlier targets itself, so Aquaman matches, though future `ProjectileAbsorber` implementations could diverge.)
- `server-go/internal/domain/arena/actor.go:3542-3549` (`executeCast`): `358902` stealth removal runs after `Cast` and `CooldownPacket`, whereas Python `tank_actions.py:1910-1914` emits `remove_buff(358902)` before `cast_packets`.

---

## Known Python Bugs (ADR-0005)

- `apocalypse_actions.py:182, 269` captures `cast['power']` at `cast()` time rather than after the 100ms windup (`apoc_cast`) or at `+100/+200ms` (`apoc_burst`). Ported faithfully to Go.
- `apocalypse_actions.py:112, 125` uses default `36`px contact radius for `346301` (ignoring XML `iWidth=96` / `iSRangeParam=48`) and `120`px explosion radius. Ported faithfully to Go.

---

## Skill Description vs Python Discrepancies

1. **Space `346301` damage scaling (`TankBaseTemplate_table.xml` `szKillerTips` & `SkillTemplate_table.xml` `346301` `szDesc2` vs `szDesc` & Python)**:
   - `szKillerTips` ("命中的目标血量越低伤害越高") and `szDesc2` ("敌方血量越少伤害越高") claim damage scales inversely with target HP.
   - `346301` `szDesc` and Python `apocalypse_actions.py:119-120` actually scale damage linearly with **flight distance**: `2.03 + 3.15 * min(1, dist / 840)` (203% to 518% physical damage).
2. **E `346201` secondary description (`SkillTemplate_table.xml` `346201` `szDesc2` vs `szDesc` & Python)**:
   - `szDesc2` claims "对前方矩形区域内敌人造成伤害并减速" (damages and slows enemies).
   - `szDesc`, `BuffTemplate_table.xml` (`346203` effect=49 visual, `346204` +50% self speed), and Python `apocalypse_actions.py:180-184` do NOT slow enemies; instead they grant Apocalypse +50% movement speed for 2s.
3. **Passive `346101` HP threshold & ICD (`BuffTemplate_table.xml` `346101`/`346113` & `SkillTemplate_table.xml` `346401` `szDesc` vs `346101` `szDesc` & Python)**:
   - `BuffTemplate` `346101` `szBuffDesc` says `<30%` HP and `iCoolTime=15000`; `BuffTemplate` `346113` says `iPersistTime=15000`; `SkillTemplate` `346401` `szDesc` says `<50%` HP with `15s` ICD.
   - `SkillTemplate` `346101` `szDesc` and Python `apocalypse_actions.py:70,75,77` use `<50%` HP and `30000ms` (30s) ICD (explicitly passing `duration=30000` to `346113`).
4. **Hitbox/AoE dimensions (`SkillTemplate_table.xml` vs Python)**:
   - `346301` XML has `iWidth=96`, `iSRangeParam=48`; Python uses `36`px projectile contact and `120`px explosion radius.
   - `346401` XML has `iSelectRange=600`, `iSRangeParam=30`; Python uses `168`px radius for the `30`° knockback cone.
5. **Unused Skill `346501` ("疯狂扫射")**:
   - Exists in `SkillTemplate_table.xml`, unused by Python `apocalypse_actions.py` (burst shots fire `346100` with `speed_multiplier=1.5` and `1.5x` raw).
