# Parity Report: battle_progression

- **Python oracle**: `server/domain/battle/battle_levels.py`, `server/domain/battle/map_objects.py`
- **Go targets**: `server-go/internal/domain/arena/battle_levels.go`, `server-go/internal/domain/arena/map_objects.go`, `server-go/internal/domain/arena/actor.go`, `server-go/internal/domain/arena/arena.go`, `server-go/internal/domain/modes/entry_snapshot.go`
- **Status**: `fixed` (ready for `verified` once `geometry/battle_map.go` external build break is resolved)

## Findings

| Severity | Finding | Resolution |
|---|---|---|
| High | `battle_levels_test.go` failed to load catalog (`../../../data` vs `../../../../data`), constructed `Arena` without a `BattleMap`, and had an off-by-one-level expectation for 1000 EXP (level 5 `nExp=295` reaches level 6 exp 120, not level 5 exp 415). | Fixed `battle_levels_test.go` to use `loadArenaTestCatalog`, `mustNewArena`, and verified Python oracle `level=6 exp=120`. |
| High | `BattleLevelState` and `MapObjectsState` lacked wiring into `TankActor`, `Arena`, `entry_snapshot.go`, and `app/battle/shared.go` (Fixed). | Wired `BattleLevel` onto `TankActor` (including `handleDeath` -> `RewardBattleLevelDeath`, `SkillCooldown` -> `BattleLevelCooldown`, `entry_snapshot.go` `EncodeTankInfo` `battle_exp`/`battle_level`) and `MapObjects` onto `Arena` (`Step` -> `TickMapObjects` + `AirDropTick`, `handleDeath` -> `HandleMapObjectDeath`, `OnGrantXP` -> `GrantBattleExp`, `shared.go` -> `InstallMapObjects`). |

## Function map

| Python function | Go symbol | Status | Notes |
|---|---|---|---|
| `battle_levels.enabled` | `BattleLevelsEnabledForActor` | match | Maps 12, 14, 50, 169; excludes NPCs/summons/map objects |
| `battle_levels.refresh_stats` | `RefreshBattleLevelStats` | match | Rebuilds `iHp`, `iAttack`, `iEgAtk` without healing |
| `battle_levels.cooldown` | `BattleLevelCooldown` | match | Wired via `(*TankActor).SkillCooldown` and `CrystalCombat.Cooldown` |
| `battle_levels.grant` | `GrantBattleExp` | match | Multi-level up, `S1595`/`S1585`/`S1560`/`S1564`, Nezha form MaxHP scaling |
| `battle_levels.reward_death` | `RewardBattleLevelDeath` | match | Wired in `(*TankActor).handleDeath` |
| `map_objects.install` / `tick` / `air_drop_tick` / `death` | `InstallMapObjects` / `TickMapObjects` / `AirDropTick` / `HandleMapObjectDeath` | match | Wired in `Arena.Step`, `TankActor.handleDeath`, and `app/battle/shared.go` |

## Cross-package callers/callees audit

- **Entry & Wire**: `EncodeTankInfo` in `modes/entry_snapshot.go` now reads `actor.BattleLevel.Exp` and `actor.BattleLevel.Level`.
- **Arena & Death**: `TankActor.handleDeath` awards battle EXP via `RewardBattleLevelDeath` and triggers `HandleMapObjectDeath` for map objects.
- **Deadlines**: `MapObjects.AirDropDueAt` is registered in `Arena.Deadlines` and shifted by `Arena.ShiftAll`.

## Known Python bugs ported faithfully

- Level 20 cap clears leftover EXP (`exp = 0`) and ignores subsequent `GrantBattleExp` calls.
- `30101` map shield absorbs basic attacks when `MapShieldHits > 0` and attacker lacks `30102`.

## Python-oracle verification

- Verified `BattleExpTemplate_table.xml` (`nMode=1`) against Python `battle_levels.grant(actor, 1000)` -> `level=6, exp=120, iHp=3416.187600, iAttack=349.700064`.
- Verified `S1595` (`<IB`), `S1585` (`<HhhB`), and `S1560` (`<IBi`) byte layouts against Python `struct.pack`.

## Tests added / run

- `TestBattleLevelsWirePackets`, `TestBattleLevelsEnabled`, `TestBattleLevelsGrantMultiLevelAndNezhaForm`, `TestBattleLevelsRewardDeath` in `server-go/internal/domain/arena/battle_levels_test.go`.
- `TestMapObjectsInstallTickAndDeath` in `server-go/internal/domain/arena/map_objects_test.go`.
