# Parity review: pvp_modes

- Python: `server/domain/modes/death_mode.py`, `base_mode.py`, `cow_objectives.py`, `death_city.py`, `escort_mode.py`, `fastfood_map.py`, `lightning_map.py`, `maya_map.py`, `occupy_rules.py`, `quicksand_map.py`, `totem_objectives.py` (plus `server/domain/battle/map_portals.py`)
- Go: `server-go/internal/domain/modes/map_modes.go`, `server-go/internal/domain/modes/mode_actors.go`, `server-go/internal/domain/modes/pk_runtime.go`, `server-go/internal/domain/modes/entry_snapshot.go`, `server-go/internal/app/battle/shared.go`
- Guideline: `docs/agents/parity-bug-hunting.md`
- Date: 2026-11-24
- Recommended Status: `verified`

## Findings

| # | Severity | Area | Python behaviour | Go behaviour | Fix |
|---|---|---|---|---|---|
| 1 | High | `map_modes.go` `math.Round(` (10 occurrences) | Python `round()` uses IEEE-754 half-to-even (banker's rounding) for cart/tornado position interpolation, route duration, and `progress()`. | Used `math.Round(`. | Replaced all 10 `math.Round(` calls with `pycompat.Round(`. |
| 2 | High | `map_modes.go:TickOccupy` (simultaneous 1000-point tie) | `occupy_rules.py:98` -> `pk_rules.finish()` picks `1 if s1 > s2 else 2 if s2 > s1 else 0` (draw when tied at 1000). | Gave Camp 1 victory even on a 1000-1000 tie. | Fixed to compare `o.Scores[1]` vs `o.Scores[2]` (`Winner = 0` on tie). |
| 3 | Medium | `map_modes.go:CheckDeathRound`, `DeathAlivePacket`, `TickDeathHazards` | `death_mode.py:40` excludes NPCs/summons and uses exact `Fraction(hp)/Fraction(max_hp)` for tie-break. | Did not filter `a.IsNPC` and used `float64` ratios. | Added `a.IsNPC` filters and exact `*big.Rat` HP-ratio sum. |
| 4 | Medium | `map_modes.go:TickDeathHazards` (Map 40 vent end boundary) | `death_city.py:78,104`: if `now == vent_end_at`, ticks at `vent_tick_at` first and removes vent at end of loop. | Only removed vents when `nowMS > v.EndAt.AtMS`. | Added end-of-loop removal when `nowMS == v.EndAt.AtMS`, plus `SyncShiftedVents()` for dynamic `Vents` on `ShiftAll`. |
| 5 | Low | `map_modes.go:TickCow` stasis guard & `sort.Slice` | `cow_objectives.py:175` `eligible()` checks `is_untargetable()` (including `in_stasis()`); deterministic sorting. | Checked `!a.Untargetable` without `a.InStasis` and used `sort.Slice`. | Added `a.InStasis` guard and replaced all `sort.Slice` calls with `sort.SliceStable`. |
| 6 | High | Live `arena.TankBehavior` mode actors & `app/battle/shared.go` wiring | Python spawns `BaseRobot`, `BombCart`, `CowObject`, `MineSpider`, `Tornado`, `Mascot`, `EnergyTower`, `ElectricTower`, `TotemObject` as live actors, emits `S1501`/`S1556`/`S1559`/`S1565`/`S1589`/`S1732`/`S1735`/`S1736`, and runs `tick()` hooks every tick. | `map_modes.go` only had pure state/tick functions; mode actors and `ModeController` were absent. | Implemented all 9 `arena.TankBehavior` actors, `StaticModePackets`, `PortalLanding`, `ModeController.Tick`, and `OnModeActorDeath` in `mode_actors.go`, and wired them into `app/battle/shared.go` & `entry_snapshot.go`. |

## Function map

| Python | Go | Status | Notes |
|---|---|---|---|
| `death_mode.install` / `check_round` / `transition` / `hazard_tick` / `alive_packet` / `round_packet` | `InstallDeath`, `CheckDeathRound`, `TransitionDeathRound`, `TickDeathHazards`, `DeathAlivePacket`, `DeathRoundPacket`, `ModeController.tickDeath` | match | Pure state/tick logic, `S1736`/`S1734`/`S1735`/`S1501`/`S1558` locks, and round respawn wired into `Arena`. |
| `death_city.install` / `tick` | `InstallDeath(40, ...)`, `DeathState.SpawnVent`, `DeathState.SyncShiftedVents`, `TickDeathHazards`, `ModeController.tickDeath` | match | 20s vent spawn, 2s burst (50 dmg), 500ms tick (25 dmg), 5..10% escalating radiation, stasis safe-zone reset, `10301001`/`10301002`/`10301004`/`10301006`/`10301007` buffs, `ShiftAll` vent sync. |
| `escort_mode.BombCart` / `progress` / `tick` | `NewBombCart`, `BombCartState.PositionAt`, `BombCartState.Progress`, `BombCartBehavior`, `InstallEscort`, `DestroyCart`, `TickEscort` | match | Live `BombCartBehavior` (`S1556`, `70000xx` buffs, `S1553`/`S1554`), `pycompat.Round`, `DeadlineShifter`, and Map 70 progress win/tie-break. |
| `occupy_rules.install` / `wire` / `snapshot` / `tick` | `InstallOccupy`, `FlagWire`, `OccupySnapshotPacket`, `OccupyScorePacket`, `TickOccupy`, `PKRuntime.tickOccupy` | match | `S1565` (`2+20*N` bytes), `S1732` (12 bytes), 3-flag double bonus, simultaneous 1000-score draw, reconnect snapshot. |
| `base_mode.install` / `tick` / `respawn_delay` / `BaseRobot` | `InstallBase`, `TickBase`, `BaseRespawnDelayMS`, `IsTurretLocked`, `OnBaseDestroyed`, `BaseRobotBehavior` | match | Live `BaseRobotBehavior` (single `1000165` shot, speed 217, 90px AoE, 1.5x structure dmg) + wave spawner wired. |
| `maya_map.install` / `chieftain_death` / `tick` / `MineSpider` | `InstallMaya`, `OnChieftainDeath`, `TickMaya`, `MineSpiderBehavior`, `openSpiderNest`, `OnModeActorDeath` | match | 90s quest (`S1501`), `MineSpiderBehavior` dormant->`Activate`->144px 500-dmg AoE self-destruct, and `OnModeActorDeath` wired. |
| `quicksand_map.Tornado` / `tick` | `InstallQuicksand`, `TickQuicksand`, `TornadoBehavior` | match | Live `TornadoBehavior` (3s warning `S1501`, `S1556` + `10400192`, route loop, 200ms/120px hit `10400191`/`93`/`96`, `DeadlineShifter`). |
| `lightning_map.EnergyTower` / `ElectricTower` / `tick` | `TickLightning`, `EnergyTowerBehavior`, `ElectricTowerBehavior` | match | Energy 30s CD (`10001321`/`10001322`), Electric homing `1000114`/`1001114` 5-chain + 1s delayed `150` true dmg (`10001141`), wall/water LOS, `DeadlineShifter`. |
| `fastfood_map.Mascot` | `InstallFastfood`, `TickFastfood`, `MascotBehavior` | match | Live `MascotBehavior` (`249`/`250` buff, `Cast=false`, 10s `300+5%` heal within 216px + `1000058` FX, `DeadlineShifter`). |
| `cow_objectives.CowObject` / `tick` | `TickCow`, `CowObjectBehavior` | match | Live `CowObjectBehavior` (`S1556` `-1` HP, `240px` herd radius, `100+12*(n-1)` speed, `50313`/`50315` buffs, 3s respawn, 25-pt win, `DeadlineShifter`). |
| `totem_objectives.TotemObject` | `TotemState.DestroyTotem`, `TickTotems`, `TotemObjectBehavior` | match | Live `TotemObjectBehavior` (XML stats, `ColorBuff`, `RejectBuff`, 30s respawn). |
| `map_portals.install` / `snapshot` / `tick` / `landing` | `InstallPortals`, `PortalsSnapshotPacket`, `TickPortals`, `PortalLanding`, `portalLanding` | match | `S1589`, `PortalExitID` clear, `PortalLanding` obstacle-free 24px cell search, and reconnect snapshot wired. |

## Cross-package callers/callees audit

- **Callers in `app/battle/shared.go`**:
  - `StartSharedMatch` calls `modes.InstallPKRuntime` and `modes.InstallModeActors`, and wires `ar.SetTickHook` to run `sh.modeCtrl.Tick` on every tick (even when `EnableBotAI` is false) and `ar.SetDeathHook` to run `modes.OnModeActorDeath`.
  - `InitialSnapshotFor` and `ReconnectPlayer` call `modes.BuildEntrySnapshotWithRuntime`, which invokes `modes.StaticModePackets` (`S1556`), `OccupySnapshotPacket` (`S1565`), `PortalsSnapshotPacket` (`S1589`), and `encodeDeathRoundPacket` (`S1734`).
  - `finishSharedMatch` calls `sh.PK.ResolveWinner` and `sh.PK.FinishWithEscort` so objective winners are never overwritten by `res.WinnerCamp`.
- **Deadlines & `ShiftAll`**:
  - All 9 mode behaviors implement `arena.DeadlineShifter` where applicable (`BaseRobotBehavior`, `BombCartBehavior`, `CowObjectBehavior`, `MineSpiderBehavior`, `TornadoBehavior`, `MascotBehavior`, `EnergyTowerBehavior`, `ElectricTowerBehavior`).
  - `DeathState.SyncShiftedVents()` propagates `ShiftAll` deltas applied to `DeathState.Begin` onto dynamically spawned `Vents`.

## Known Python bugs ported faithfully

- `cow_objectives.py:138-144` increments `pk['scores'][barn_camp]` (where `barn_camp == 3 - cow.camp`), meaning pushing the opponent's cow into your barn awards the point to `barn_camp`; `CowObjectBehavior` preserves `cow.BarnCamp`.
- `occupy_rules.py:98` delegates to `pk_rules.finish()` which resolves simultaneous 1000-score ties as a draw (`Winner = 0`), faithfully matched in `TickOccupy`.
- `death_city.py:140-144` resets `radiation_steps[actor.id] = 0` inside the safe zone before `if actor.in_stasis(): continue`, so stasis inside the safe zone still resets radiation stacks.

## Python-oracle verification

- Verified `DeathCenter`, `DeathRoundPacket` (`S1734`), `EscortSpeeds`, `FlagWire`, and `BaseRespawnDelayMS` against `testdata/golden/m5_modes_pve_vectors.json`.
- Generated exact `struct.pack` hex in Python 3.12 for `S1736` (`<II`), `S1565` (`<H`+`<4iI`), `S1732` (`<3i`), `S1589` (`<H`+`<ii`), and `S1556` (`<IIIhhiBiIiH` for `BombCart` and `-1`-HP `CowObject`) and asserted `bytes.Equal`.
- Verified Python banker's rounding (`round(2.5) == 2`) via `BombCart.PositionAt`.

## Tests added / run

- `TestMapModesGoldenPacketsAndTieBreakParity` in `server-go/internal/domain/modes/map_modes_parity_test.go`.
- `TestModeActorsGoldenS1556AndBombCartEscortTieBreak` and `TestBaseRobotAndTowerAndMascotAndSpiderAndTornadoBehaviors` in `server-go/internal/domain/modes/mode_actors_test.go` (live `Arena` E2E coverage for all 9 `TankBehavior` mode actors, `ShiftAll` on `BombCartBehavior`/`TornadoBehavior`/`MascotBehavior`/`DeathState.Vents`, `StaticModePackets`, `PortalLanding`, and `PKState.FinishWithEscort`).
- Ran `cd server-go && go test -race -count=1 ./internal/domain/modes/... ./internal/app/battle/...`.
