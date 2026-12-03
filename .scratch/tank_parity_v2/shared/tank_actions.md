# Phase 1 Parity Report: `tank_actions`

- **Python Oracle**:
  - `server/domain/battle/tank_actions.py`
  - `server/domain/battle/melee_common.py`
  - `server/domain/battle/battle_participants.py`
- **Go Targets**:
  - `server-go/internal/domain/arena/actor.go`
  - `server-go/internal/domain/arena/behavior.go`
  - `server-go/internal/domain/tanks/kit_helpers.go`
  - `server-go/internal/domain/tanks/factory.go` (shared helpers `piercingStep`, `aimedPoint`, `inCone`, etc.)

## Function Parity Table

| Python Symbol | Go Symbol | Status | Notes |
|---|---|---|---|
| `TankActions.__init__` | `NewTankActor` | `match` (with intentional user extensions) | Commit `5746057b` added `ApplySkinStats` and `nBullet` fallback |
| `TankActions.enemy` | `TankActor.Enemy` | `match` | Same sort tuple `(not alive, untargetable, dist, id)` |
| `TankActions.position_at` | `TankActor.PositionAt` | `match` | Uses `pycompat.Round` |
| `TankActions._set_motion` | `TankActor.SetMotion` / `SetDashMotionThroughObstacles` | `match` | `allow_pass_water` supported via `ClipDashMotion` |
| `TankActions.stop_position` | `TankActor.PeekStopPosition` / `StopPosition*` | `match` | Pure query separated cleanly from mutating stop |
| `TankActions.move_destination` / `blink_destination` | `MoveDestination` / `BlinkDestination` | `match` | |
| `TankActions.in_stasis` / `is_untargetable` / `is_area_targetable` | `InStasis` / `IsUntargetable` / `IsAreaTargetable` | `match` | `AreaWhileUntargetableProvider` preserves Dora flight rule |
| `TankActions.cc_immune` / `damage_immune` | `CCImmune` / `DamageImmune` | `match` | All buff IDs and World Boss `10200994` match |
| `TankActions.attr_bonus` / `combat_stat` / `fire_interval` | `AttrBonus` / `CombatStat` / `FireIntervalMS` | `match` | APD Decimal `prec=60`, `pycompat.Round`, `GuildWeakenFactor` |
| `TankActions.projectile_blocked` | `ProjectileBlockedInArena` / `ProjectileBlocked` | `match` | |
| `TankActions.cleanse` / `strip_defenses` | `Cleanse` / `StripDefenses` / `DefenseBuff` | `match` | |
| `TankActions._speed` / `sync_speed` | `Speed` / `SyncSpeed` | `match` | |
| `TankActions.blocked` / `skill_sealed` | `Blocked` / `SkillSealed` | `match` | |
| `TankActions._buff` | `ApplyBuff` | `match` | All CC duration modifiers, stack rules, `S1558`/`S1581`, `OnControl` |
| `TankActions.remove_buff` | `RemoveBuff` / `RemoveBuffByTemplate` | `diff` | Missing-buff fallback in `RemoveBuffByTemplate` skipped dependent buff/flag cleanup (`30101`, `323301`, `311201`, `30102`) |
| `TankActions.add_shield` / `restore_hp` | `AddBuffShield` / `AddShield` / `RestoreHP` | `match` | |
| `TankActions.commit_hp` / death | `CommitHP` / `handleDeath` | `match` | `handleDeath` cleans up `OnDeath` & `OnTargetDeath` before clearing shields |
| `TankActions._respawn` | `Respawn` | `intentional diff` | Commit `5746057b` set `PKSafeUntil = nowMS+3000` (Py `2000`), added PK spawn buff `1` and skin buff `10200629` |
| `TankActions.damage` | `Damage` | `match` | Reductions, crit, `LimitHit`, `BlockHit`, `PreventLethalHit`, `OnShieldBreak`, `Lifesteal`, `OnDamage*`, `EmergencyReactor` |
| `TankActions.shoot` / `_flight` | `Shoot` / `FlightStep` | `match` | |
| `TankActions.handle` | `HandleInput` / `executeCast` | `intentional diff` | Commit `5746057b` intentionally preserves rune stealth `30105` on cast/attack |
| `melee_common.piercing_step` | `tanks.piercingStep` (`factory.go`) | `diff` | Bug in `wallFrac` overwrite before `staticWallFrac` check caused water-stopped shots to emit `BlownBullets` instead of `ExpiredBullets` when a static wall was also on segment |
| `melee_common.in_strip` | `kit_helpers.stripEnemyTargets` | `diff` | `stripEnemyTargets` calls `stripHitCircleDistance <= 36.0` (capsule) instead of `geometry.InStrip` (exact rect); callers `zoro.go` & `kirito.go` also use `in_strip` in Python |

## Findings by Severity

1. **[Medium] `factory.go:428-489` (`piercingStep` water vs static wall bullet event)**:
   - `wallFrac = waterFrac` overwrites `wallFrac` before line 484 checks `wallFrac == staticWallFrac(...)`. When both a static wall and a water wall intersect the segment with `waterFrac < wallFrac`, `piercingStep` mistakenly emits `BlownBullets` instead of `ExpiredBullets`.
   - **Fix**: Record `waterStopped := hasWaterWall && (!hasStaticWall || waterFrac <= wallFrac)` before overwriting `wallFrac`, matching `actor.go:3266`.
2. **[Medium] `kit_helpers.go:158-169` (`stripEnemyTargets` vs `melee_common.in_strip`)**:
   - `stripEnemyTargets` checks `stripHitCircleDistance(...) <= 36.0` instead of `geometry.InStrip`. Since `kirito.go:466` passes full width `300` as `halfWidth`, we add `inStripEnemyTargets` in `kit_helpers.go` wrapping `geometry.InStrip` so Phase 2 `zoro` and `kirito` agents can switch cleanly with exact Python `width` args.
3. **[Low] `actor.go:459-490` (`RemoveBuffByTemplate` absent/expired fallback)**:
   - When the buff is not in `t.Buffs`, `RemoveBuffByTemplate` only clears `t.AthenaShield = nil` for `359201`, omitting `t.MapShieldHits = 0` (`30101`) and dependent buff removals (`323301 -> 323302/323303`, `311201 -> 311202/311203/311204`, `30102 -> 30108/30109`) that Python `tank_actions.remove_buff` executes unconditionally.
   - **Fix**: Mirror Python's dependent cleanup in the fallback path of `RemoveBuffByTemplate`.

## Intentional User Divergences (Preserved, Not Reverted)
- `actor.go:2107, 2131-2146` (`5746057b`): `PKSafeUntil` duration `3000ms` (Python `2000ms`), PK respawn shield buff `1`, and skin born buff `10200629`.
- `actor.go:3506-3560` (`5746057b`): Rune stealth `30105` is preserved on attack/cast until duration expires (Python `tank_actions.py:1912` removes `30105`; verified in `actor_parity_test.go:296` and `baymax_parity_test.go:187`).
