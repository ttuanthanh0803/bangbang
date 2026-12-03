# Parity Report: guild_combat

- **Python oracle**: `server/domain/battle/guild_combat.py`
- **Go targets**: `server-go/internal/domain/arena/guild_combat.go`, `server-go/internal/domain/arena/actor.go`, `server-go/internal/domain/arena/arena.go`, `server-go/internal/domain/modes/entry_snapshot.go`, `server-go/internal/app/battle/manager.go`, `server-go/internal/app/battle/shared.go`
- **Status**: `fixed` (ready for `verified` once `geometry/battle_map.go` external build break is resolved)

## Findings

| Severity | Finding | Resolution |
|---|---|---|
| High | `GuildCombat` lacked wiring from `guild_combat.go` into `TankActor`, `Arena`, `entry_snapshot.go`, and `app/battle` (Fixed). | Wired `Guild` (`*GuildActorState`) onto `TankActor`, `ApplyGuildPassives` + `SpawnGuildPassives` in `Arena.AddActor`/`Respawn`/`Update`, `GuildWeakenFactor` in `CombatStat`/`FireIntervalMS`/`Speed`, `CastGuildSkill` on `slot == 4` in `executeCast`, `BreakGuildStealth` on cast/attack, `EnhanceGuildExtraShots` in `Shoot`, and `GuildSlotInfo` in `entry_snapshot.go`. |
| Medium | `AttrBonus` and `Speed` needed to skip Guild passive (`500101..508109`) and weaken (`510801..510839`) buff templates. | Added `IsGuildPassiveBuff(b.TemplateID) || IsGuildWeakenBuff(b.TemplateID)` guard in `actor.go` buff aggregation loops. |

## Function map

| Python function | Go symbol | Status | Notes |
|---|---|---|---|
| `apply_passives` | `ApplyGuildPassives` | match | Called in `Arena.AddActor` and `RefreshStatsOpts` |
| `weaken_factor` | `GuildWeakenFactor` | match | Called in `CombatStat`, `FireIntervalMS`, and `Speed` |
| `spawn_passives` | `SpawnGuildPassives` | match | Called in `Arena.AddActor`, `Respawn`, and `Update` |
| `slot` | `GuildSlotInfo` / `NotifyGuildSlot` | match | Called in `modes/entry_snapshot.go::buildSelfDataPacket` |
| `cast` | `CastGuildSkill` | match | Called in `(*TankActor).executeCast` when `req.Slot == 4` |
| `break_stealth` | `BreakGuildStealth` | match | Called in `(*TankActor).executeCast` when `510501` stealth version unchanged |
| `extra_shots` | `EnhanceGuildExtraShots` | match | Called in `(*TankActor).Shoot` |

## Cross-package callers/callees audit

- **Entry & Wire**: `C503` (`MsgCBattleSkill`) with `slot == 4` bypasses `Cooldowns.Has(slot)` in `HandleInput` and dispatches to `CastGuildSkill` in `executeCast`.
- **Snapshot**: `modes/entry_snapshot.go::buildSelfDataPacket` appends slot `4` from `arena.GuildSlotInfo(viewer.Guild, viewer, nowMS)` into `S1550`.
- **Deadlines & ShiftAll**: `GuildActorState.ReadyAt` is registered on `Arena.Deadlines` in `registerActor`.

## Known Python bugs ported faithfully

- `510501` guild stealth is only broken if `BuffVersion(510501)` matches the pre-cast version (so casting the stealth skill itself does not immediately break its own buff).
- `GuildWeakenFactor` multiplies speed before rounding and scales `CombatStat` / `FireIntervalMS` outside `AttrBonus`.

## Python-oracle verification

- Verified against `server/domain/battle/guild_combat.py` for passive application, weaken factor, slot 4 `C503` casting, group 2000 bleed ticks, group 3300 E-cooldown reduction, and 510401 extra split shots.

## Tests added / run

- `TestGuildCombatEndToEnd` and `TestGuildCombatSlot4HandleInputWiring` in `server-go/internal/domain/arena/guild_combat_test.go`.
