# Parity Report: tank_actions

- **Python oracle**: `server/domain/battle/tank_actions.py`
- **Go target**: `server-go/internal/domain/arena/actor.go`
- **Status**: `fixed` (ready for `verified` once `geometry/battle_map.go` external build break is resolved)

## Findings

| Severity | Finding | Resolution |
|---|---|---|
| High | `TankActor` lacked wired hooks for `CrystalCombat` (flat stats, `AttrBonus`, `Speed`, `SkillCooldown`, `Critical`, `Vamp`, `RegenTick`), `GuildCombat` (`ApplyGuildPassives`, `GuildWeakenFactor`, `SpawnGuildPassives`, `CastGuildSkill` slot 4, `BreakGuildStealth`, `EnhanceGuildExtraShots`), `BattleLevels` (`RewardBattleLevelDeath`), and `MapObjects` (`HandleMapObjectDeath`). | Wired all hooks into `TankActor` (`NewTankActor`, `Speed`, `AttrBonus`, `FireIntervalMS`, `CombatStat`, `SkillCooldown`, `Damage`, `Shoot`, `handleDeath`, `Respawn`, `executeCast`, `Update`) with zero side effects for actors without loadouts/battle levels. |
| Medium | `Cleanse` did not notify external behaviors to clear attacker marks/loans matching Python `tank_actions.py:334-337` (Naruto `e_hits` and Dracula `link` / `stat_loans`). | Introduced `CleanseTargetObserver` interface in `arena/behavior.go`; iterated arena actors in `Cleanse` and implemented on Naruto, Kakashi, and Dracula. |
| Medium | Map 40002 World Boss energy beam state (`beam_active`) in Python `tank_actions.py:273-288, 303-318, 381-396` was not checked in `DamageImmune`, `Blocked`, and `SkillSealed`. | Added Map 40002 beam buff `10200994` checks and `SkillSealer` behavior hook in `actor.go` and implemented in `world_boss_npc.go`. |
| Medium | Baymax (10000073) immediate emergency reaction on damage in Python `tank_actions.py:465-467` was not triggered in `Damage`. | Added `EmergencyReactor` interface in `behavior.go`, called in `(*TankActor).Damage`, and implemented in `baymax.go`. |

## Function map

| Python method | Go method | Status | Notes |
|---|---|---|---|
| `__init__` | `NewTankActor` | match | Applies crystal + military flat stats when `LoadoutEligible` |
| `attr_bonus` | `(*TankActor).AttrBonus` | match | Adds crystal bonus; skips Guild passive/weaken templates |
| `combat_stat` / `fire_interval` / `_speed` | `CombatStat` / `FireIntervalMS` / `Speed` | match | Applies `GuildWeakenFactor` and crystal speed bonus |
| `skill_cooldown` | `(*TankActor).SkillCooldown` | match | Delegates to `CrystalCombat.Cooldown` / `BattleLevelCooldown` |
| `damage` | `(*TankActor).Damage` | match | Applies `CrystalCombat.Critical`, `30101` map shield hits, `CrystalCombat.Vamp` |
| `commit_hp` | `(*TankActor).CommitHP` + `handleDeath` | match | Calls `RewardBattleLevelDeath` and `HandleMapObjectDeath` |
| `shoot` | `(*TankActor).Shoot` | match | Calls `EnhanceGuildExtraShots` and `enhanceMapAmmoShot` |
| `handle` | `(*TankActor).HandleInput` + `executeCast` | match | Dispatches slot 4 to `CastGuildSkill` and breaks `510501` guild stealth |
| `update` | `(*TankActor).Update` | match | Calls `CrystalCombat.RegenTick` and `SpawnGuildPassives` |

## Cross-package callers/callees audit

- All `TankActor` lifecycle hooks (`OnDamage`, `OnShieldBreak`, `OnDeath`, `OnTargetDeath`, `Interrupt`) match Python `tank_actions.py` ordering.
- `C503` `HandleInput` does not pre-block `t.Blocked` before `executeCast`, preserving cancel/recast behavior.
- All `Deadline` fields on `TankActor`, `CrystalCombat`, and `GuildActorState` are registered on `Arena.Deadlines`.

## Known Python bugs ported faithfully

- `510501` guild stealth is only removed if `BuffVersion(510501)` matches the pre-cast version.
- `30101` map shield absorbs basic hits when `MapShieldHits > 0` and attacker lacks `30102`.

## Python-oracle verification

- Verified all hook call sites and ordering against `server/domain/battle/tank_actions.py` lines 1-1916.

## Tests added / run

- `TestCrystalCombatActorWiring` in `crystal_combat_test.go`, `TestGuildCombatSlot4HandleInputWiring` in `guild_combat_test.go`, `actor_parity_test.go`, and `TestGoldenDiffAll81M6Tanks`.
- `TestActorCleanseObserverWorldBossBeamAndEmergencyReactor` in `server-go/internal/domain/arena/actor_parity_test.go`.
- `TestNarutoCleanseTargetObserver` in `server-go/internal/domain/tanks/naruto_parity_test.go`.
- `TestDraculaCleanseTargetObserver` in `server-go/internal/domain/tanks/dracula_parity_test.go`.
- `TestBaymaxEmergencyReactor` in `server-go/internal/domain/tanks/baymax_parity_test.go`.
