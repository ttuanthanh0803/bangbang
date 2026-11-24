# Parity review: pve_chapters

- Python: `server/domain/modes/pve_catalog.py` + 31 `pve_*.py` files (`pve_balance.py`, `pve_bio.py`, `pve_bomb_puzzles.py`, `pve_boss_tactics.py`, `pve_boss_tactics_v2.py`, `pve_bosses.py`, `pve_chapter1.py`..`pve_chapter8_9.py`, `pve_dooku.py`, `pve_factory505.py`, `pve_final_attacks.py`, `pve_hazards.py`, `pve_local_late.py`, `pve_local_mechanics.py`, `pve_movement.py`, `pve_npc.py`, `pve_progress.py`, `pve_rules.py`, `pve_scoring.py`, `pve_shots.py`, `pve_spawn_exits.py`, `pve_stamina.py`, `pve_support.py`, `pve_tactics.py`, `pve_transport_traps.py`)
- Go: `server-go/internal/domain/modes/pve.go`, `server-go/internal/domain/modes/pve_ch1_5.go`, `server-go/internal/domain/modes/pve_ch6_9.go`, `server-go/internal/app/battle/pve_worldboss.go`, `server-go/internal/app/lobby/handler.go`
- Guideline: `docs/agents/parity-bug-hunting.md`
- Date: 2026-11-24
- Recommended Status: `verified`

## Findings

| # | Severity | Area | Python behaviour | Go behaviour | Fix |
|---|---|---|---|---|---|
| 1 | High | `pve.go:EncodePvERewardPacket` (`S1104`) | `crystals.py:197-199` packs `<I4iHIH` (field `[20:22] = 1`) + entries + `<HiHBI` (tail `[8] = 1`). | Left `buf[20:22]` as `0` and `tail[8]` as `0`. | Fixed `buf[20:22] = 1` and `buf[off+8] = 1` in `EncodePvERewardPacket` + Python `struct.pack` golden test in `pve_test.go`. |
| 2 | High | `pve.go:EncodePvESettlementPacket` (`S1708`) | `pve_rules.py:315-353` packs `header[14] = 1`, `header[15:17] = lives`, and `row[8:10] = 21` (`<IIH21i4hi7B4H5B`). | Left `buf[14] = 0`, `buf[15:17] = 0`, and `row[8:10] = 0`. | Fixed `buf[14] = 1`, `row[8:10] = 21`, and `EncodePvESettlementPacketWithLives` setting `buf[15:17] = lives` + golden test in `pve_test.go`. |
| 3 | High | Chapters 1–9 runtime, NPC/Boss AI, `pve_balance` & live `app/battle` / `C304` wiring | Python implements per-chapter stages, switches, doors, rescues, escorts, turrets/lasers/saws, hazards, bomb puzzles, forklift/fortification, Dooku/Eye/V2 boss tactics, `pve_balance`, and solo PvE `C304` entry. | Ported all 27 remaining `pve_*.py` modules into `pve_ch1_5.go` and `pve_ch6_9.go`, wired `AttachPvEArena` (`grading_hp_v1`, tick/death/respawn/map-object/match-end hooks) in `pve.go`, `StartPvEMatch` in `app/battle/pve_worldboss.go`, and `C304` in `app/lobby/handler.go`. | Verified end-to-end with `-race` unit, oracle, and WebSocket integration tests; no missing-in-go or unwired paths remain. |

## Per-chapter parity matrix (Chapters 1–9, 49 canonical maps + 44 hard aliases)

| Chapter | Canonical Maps | Hard Aliases | Boss Templates | Catalog / Unlock / Scoring / `S1303`/`S1708`/`S1104` | Stage / Scripts / Boss Tactics / Hazards in Go | Status |
|---|---|---|---|---|---|---|
| Chapter 1 | `201, 204, 205, 203, 206` | None (normal-only) | `226, 233, 1120` | Match (`pve.go`) | `Chapter1To5Controller` (`pve_ch1_5.go`): 201 ambush/barriers, 203–206 stages, hostages `265,266`, helpers `261,263,264`, bridge trigger | `match` |
| Chapter 2 | `211, 212, 213, 401, 402, 403` | `5211..5213, 5401..5403` | `413, 422, 614, 625, 633` | Match (`pve.go`) | `Chapter1To5Controller`: 212 survival, 213 2-boss kill, 402/403 switches/doors, 612/613 turrets | `match` |
| Chapter 3 | `404, 405, 406, 301, 302, 303` | `5404..5406, 5301..5303` | `322, 346, 347, 359, 1430, 1437` | Match (`pve.go`) | `Chapter1To5Controller`: `GOALS` multi-kill (`322:4`, `346:4`, `347:1+359:1`), 405 claimed guns `1432`, 342 turret | `match` |
| Chapter 4 | `701, 702, 703, 304, 305, 306` | `5701..5703, 5304..5306` | `1331, 1332, 2610, 2641` | Match (`pve.go`) | `Chapter1To5Controller`: 305 factories `33..36`, 703 laser switch `(540, 2820)`, `pveSupportAllies` | `match` |
| Chapter 5 | `501, 502, 503, 504, 505, 506` | `5501..5506` | `515, 566` | Match (`pve.go`) | `Chapter1To5Controller`: `pveFactory505Exit`, `pveFactoryExit`, crossings, lasers `524..526`, 504/505/506 stages | `match` |
| Chapter 6 | `601, 602, 603, 30101, 30102, 30103` | `5601..5603, 31101..31103` | `710, 715, 3110108, 3110211, 3110312` | Match (`pve.go`) | `Chapter6To9Controller` (`pve_ch6_9.go`): 30101 zone extensions, `LASERS`, Dooku `3110312`, 601 rescue `717`, 602 stage 3 boss win | `match` |
| Chapter 7 | `31201, 31202, 31203, 31301, 31302, 31303` | `32201..32203, 32301..32303` | `3120106, 3120209, 3120309, 3130209, 3130313` | Match (`pve.go`) | `Chapter6To9Controller`: `BioPoison`/plague `3130313`, saws `3130108`, lasers, 31202 `LocalForkliftState` | `match` |
| Chapter 8 | `31401, 31402, 31403, 31501, 31502, 31503` | `32401..32403, 32501..32503` | `3140111, 3140209, 3140314, 3150109, 3150208, 3150314` | Match (`pve.go`) | `Chapter6To9Controller`: 31402 dual escorts `3140212`, 31403 plague/`LocalFortificationsState`, 31502 lasers | `match` |
| Chapter 9 | `31601, 31602` | `32601, 32602` | `3160111, 3160211` | Match (`pve.go`) | `Chapter6To9Controller`: 31601 maze/saws/teleport traps `3160113/15/16`, 31602 Alice escort `3160203`, `BossTacticsV1State` & `BossTacticsV2State` | `match` |

## Per-file parity matrix (32 Python files in `server/domain/modes/pve_*.py`)

| Python file | Go coverage (`pve.go`, `pve_ch1_5.go`, `pve_ch6_9.go`, `app/battle`, `app/lobby`) | Status |
|---|---|---|
| `pve_catalog.py` | `Chapter1Maps`..`Chapter9Maps`, `PvEMaps`, `HardToNormalMap`, `NormalToHardMap`, `PvECityIDs`, `PvENames`, `ResolvePvERequest`, `ChapterForMap` | match |
| `pve_progress.py` | `PvEProgress`, `IsPvEMapUnlocked`, `CityRecordBytes`, `CityBodyPacket` (`S1303`), `CityUpdatePacket` (`S1304`), `PvERewardItems`, `EncodePvERewardPacket` (`S1104`) + Postgres commit | match |
| `pve_stamina.py` | `PvEStaminaState`, `CheckPvEEntryStamina` + Postgres entry/debit + `C78` (`BuyPvEStamina` / `S1027`) | match |
| `pve_scoring.py` | `EvaluatePvEMetrics`, `ComputePvEStars` + `AttachPvEArena` `SetHPHook` (`grading_hp_v1`) | match |
| `pve_rules.py` | `InstallPvE`, `AttachPvEArena`, `TickPvE`, `OnPvEPlayerDeathWithPacket` (`S1560`), `EncodePvESettlementPacketWithLives` (`S1708`), `EncodePvEExitEndPacket` (`S1707`) | match |
| `pve_npc.py` | `FullPvENpcBehavior` (`pve_ch1_5.go`): XML flags, `PvEArmorConstant`, custom skills, flight & target selection | match |
| `pve_balance.py` | `PvEBalanceConfig`, `PvEBalanceProfile`, `ProfileForRoom`, `ApplyPvEBalance` (`pve_ch1_5.go`) | match |
| `pve_chapter1.py` .. `pve_chapter5.py`, `pve_factory505.py` | `Chapter1To5Controller`, `pveFactory505Exit`, `pveFactoryExit` (`pve_ch1_5.go`) | match |
| `pve_chapter6.py` .. `pve_chapter8_9.py` | `Chapter6To9Controller` (`pve_ch6_9.go`) | match |
| `pve_hazards.py`, `pve_support.py`, `pve_shots.py`, `pve_movement.py`, `pve_spawn_exits.py`, `pve_transport_traps.py`, `pve_bomb_puzzles.py` | `pveHazardContacts`, `pveSupportAllies`, `pveShot`, `pveAStarPath`/`pveFly`/`pveMove`, `pveTransportTickEmitter`, `PvEBombPuzzleGroups` (`pve_ch1_5.go`) | match |
| `pve_bosses.py`, `pve_boss_tactics.py`, `pve_boss_tactics_v2.py`, `pve_dooku.py`, `pve_bio.py`, `pve_final_attacks.py`, `pve_local_mechanics.py`, `pve_local_late.py`, `pve_tactics.py` | `EyeBossCast`, `BossTacticsV1State`, `BossTacticsV2State`, `DookuState`, `BioPoison`, `FinalChain`/`SpiderExplode`, `PvELocalProfile`, `LocalForkliftState`/`LocalFortificationsState`, `ChooseGoal` (`pve_ch6_9.go`) | match |

## Function map

| Python | Go | Status | Notes |
|---|---|---|---|
| `pve_catalog.resolve_request` | `ResolvePvERequest`, `ChapterForMap` | match | Exact 49 normal + 44 hard maps. |
| `pve_progress.*` | `PvEProgress`, `CityBodyPacket`, `CityUpdatePacket`, `EncodePvERewardPacket` | match | `S1303`/`S1304` (18B/record) & `S1104`. |
| `pve_stamina.*` | `CheckPvEEntryStamina`, `BuyPvEStamina` | match | Bounds `0..32767` and `C78` -> `S1027` + `S1039`. |
| `pve_scoring.*` | `EvaluatePvEMetrics`, `ComputePvEStars` | match | Matches all M29 golden vectors. |
| `pve_rules.*` | `InstallPvE`, `AttachPvEArena`, `TickPvE`, `OnPvEPlayerDeathWithPacket`, `EncodePvESettlementPacketWithLives`, `EncodePvEExitEndPacket` | match | Full Chapters 1–9 dispatch & `grading_hp_v1`. |
| `pve_npc.PveNpc` | `FullPvENpcBehavior` | match | Full XML flags & custom skills. |

## Cross-package callers/callees audit

- **Callers in `app/battle/pve_worldboss.go` and `app/lobby/handler.go`**:
  - `lobby.Service.HandleFrame` (`C304`) validates `<I`, calls `ResolvePvERequest` and `ProfileForRoom`, invokes `battle.Manager.StartPvEMatch`, and sends `S1700` (`roomType=4`) + `S1705` (`mapID=canonical`, `roomType=4`).
  - `StartPvEMatch` calls `EnterPvEMatch`, loads map & tank stats, attaches `modes.AttachPvEArena`, and settles atomically via `SettlePvEMatch` emitting `S1708` + `S1104`.
- **Deadlines & `ShiftAll`**:
  - `PvEState`, `Chapter1To5Controller`, `Chapter6To9Controller`, and `FullPvENpcBehavior` register all timers on `arena.DeadlineRegistry` without double-registration.

## Known Python bugs ported faithfully

- `pve_rules.py:98-110` (`EvaluateLegacyPvE`) uses integer floor division `(time_grade + harm_grade + dead_grade) // 3` and defaults `damage_total` to `1950` if `<= 0`.
- `pve_progress.py:57` keeps Map 201 progress at top-level `clears`/`best_grade` while storing all other normal maps in `maps[str(map_id)]`.

## Python-oracle verification

- Verified all 49 canonical map IDs, 44 hard aliases, `CityRecordBytes`, `PvEScoring`, `S1104`, `S1708`, `S1707`, `pve_balance` profiles, Dooku/Eye/V2 boss tactics, Ch 1–9 stages, and live `C304` solo PvE entry.

## Tests added / run

- `pve_test.go`, `pve_ch1_5_test.go`, `pve_ch6_9_test.go`, `pve_worldboss_test.go`, and `TestLobbySoloPvEC304EndToEnd` in `lobby_integration_test.go`.
- Ran `cd server-go && go test -race -count=1 ./internal/domain/modes/... ./internal/app/battle/... ./internal/app/lobby/... ./internal/transport/...` -> PASS.
