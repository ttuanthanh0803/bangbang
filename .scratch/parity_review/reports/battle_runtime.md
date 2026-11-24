# Parity Report: battle_runtime

- **Python oracle**: `server/domain/battle/battle_runtime.py`
- **Go targets**: `server-go/internal/domain/arena/arena.go`, `server-go/internal/app/battle/manager.go`, `server-go/internal/app/battle/shared.go`
- **Status**: `fixed` (ready for `verified` once `geometry/battle_map.go` external build break is resolved)

## Findings

| Severity | Finding | Resolution |
|---|---|---|
| High | `Arena` did not hold or tick `MapObjectsState`, nor register `CrystalCombat`/`GuildActorState` deadlines on `AddActor`/`registerActor`. | Added `MapObjects *MapObjectsState` to `Arena`, registered deadlines in `NewArena`/`registerActor`, wired `TickMapObjects` + `AirDropTick` into `Arena.Step`, wired `OnGrantXP` -> `GrantBattleExp`, and wired `InstallMapObjects` + `Loadout`/`Guild` configs into `app/battle/{manager.go,shared.go}`. |

## Function map

| Python method | Go method | Status | Notes |
|---|---|---|---|
| `BattleArena.__init__` | `NewArena` | match | Initializes `MapObjects`, `Deadlines`, `DecCtx`, `Calc`, `Pending` heap |
| `BattleArena.tick` / `_map_tick` | `(*Arena).Step` | match | Pops due heap events, calls `actor.Update`, `TickMapObjects`, `AirDropTick` |
| `BattleArena.add_actor` | `(*Arena).AddActor` / `registerActor` | match | Registers deadlines, applies `ApplyGuildPassives`, spawns `SpawnGuildPassives` |
| `BattleArena.shift_all` | `(*Arena).ShiftAll` | match | Shifts `Deadlines`, heap events, projectiles, and actor deadlines without `MaxInt64` overflow |

## Cross-package callers/callees audit

- `app/battle/shared.go::StartSharedMatch` installs map objects (`arena.InstallMapObjects`) and passes `Loadout`/`Guild` configs to `arena.NewTankActor`.
- `app/battle/manager.go::StartSoloMatch` passes `PlayerLoadout`, `PlayerGuild`, `BotLoadout`, `BotGuild` to `arena.NewTankActor`.
- `Arena.ActiveCaster` and `Arena.CurrentSlot` are scoped around `executeCast` and `Update` so `tanks/factory.go::skillCooldown` resolves actor CDR cleanly.

## Known Python bugs ported faithfully

- `Arena.Step` clamps `nowMS` to `matchEndDeadline.AtMS` when `nowMS > matchEndDeadline.AtMS` and stops processing once `a.finished == true`.

## Python-oracle verification

- Verified `BattleArena._map_tick` and `BattleArena.__init__` in `server/domain/battle/battle_runtime.py` against `Arena.NewArena`, `Arena.AddActor`, `Arena.Step`, and `Arena.ShiftAll`.

## Tests added / run

- `arena_test.go`, `crystal_combat_test.go` (`TestCrystalCombatActorWiring`), `guild_combat_test.go` (`TestGuildCombatSlot4HandleInputWiring`), `map_objects_test.go`, and `app/battle` tests.
