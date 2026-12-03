# Parity review: world_boss

- Python: `server/domain/modes/world_boss_data.py`, `server/domain/modes/world_boss_mode.py`, `server/adapters/persistence/world_boss_store.py`
- Go: `server-go/internal/domain/modes/world_boss.go`, `server-go/internal/domain/modes/world_boss_npc.go`, `server-go/internal/app/battle/pve_worldboss.go`, `server-go/internal/app/lobby/handler.go`
- Guideline: `docs/agents/parity-bug-hunting.md`
- Date: 2026-11-24
- Recommended Status: `verified`

## Findings

| # | Severity | Area | Python behaviour | Go behaviour | Fix |
|---|---|---|---|---|---|
| 1 | High | `world_boss_mode.py:421-652` (`WorldBossNpc` & Arena loop) | Implements `WorldBossNpc(PveNpc)` (`cc_immune`, `restore_hp`/`commit_hp` heal block, 5% true-dmg basic + 5s burn `10200921`, minion 10% true-dmg melee, 5-phase Quake/Laser/Summon/Hole/Weak, 30-pulse `1020099` beam, `synchronize`, `resume`, `tick`). | `world_boss.go` previously modeled round records and state counters without a live `arena.TankBehavior` or `Arena` wiring. | Implemented `WorldBossNpcBehavior`, `SpawnWorldBossNpc`, `AttachWorldBossArena`, `FinishWorldBossArena`, and `worldBossPlayerBehavior` in `world_boss_npc.go`, plus `StartWorldBossMatch` in `app/battle/pve_worldboss.go`. |
| 2 | Medium | `world_boss_mode.py:327-337` (`tick` drop pickup) | Energy orb `483` pickup requires `not arena.player.in_stasis()`. | `TickDrops` previously only checked `playerAlive`. | Added `TickDropsWithStasis(playerPos, playerAlive, playerInStasis, nowMS)` and wired it in `AttachWorldBossArena`. |
| 3 | Medium | `world_boss_mode.py:151-153` (`S1707` exit packet) | `finish` emits `(1707, struct.pack('<IIIII', 0, scene_id, acct_id, 1, 0))` (20B). | `world_boss.go` lacked `WorldBossFinishPacket`. | Added `WorldBossFinishPacket(sceneID, acctID uint32)` returning `(1707, 20B)` + golden byte test in `m5_diff_test.go`. |
| 4 | Low | `world_boss.go:133` unstable sort | SQL `ORDER BY damage DESC, attained, profile_id` is deterministic. | `RankWorldBossContributions` used `sort.Slice`. | Replaced with `sort.SliceStable`. |
| 5 | Medium | `world_boss.go:299-318` (`RegisterDeadlines` on dynamic slices) | Pending callbacks in `arena.pending` are shifted together on pause/resume. | `WorldBossArenaState.Spawns` and `Drops` are value slices; registering slice element pointers in `DeadlineRegistry` would leave stale pointers on reallocation. | Updated `RegisterDeadlines` to register only fixed fields, added `WorldBossArenaState.ShiftDeadlines`, and implemented `WorldBossNpcBehavior.ShiftDeadlines` (`arena.DeadlineShifter`) for `Arena.ShiftAll`. |
| 6 | Medium | `world_boss_store.py` & `sixcube_server.py:997-1026` (`C350`/`C556`/`C557`/`C60002` + `deliver`) | `C350` enters World Boss, `C556`/`C557` toggle UI and push `S1951`/`S1952`, `C60002` pushes `S60003`, and `deliver()` grants `REWARD_V3` on `C165`/transition. | Opcodes were allowlisted but lacked handlers in `lobby/handler.go` and `SyncWorldBoss`/`DeliverWorldBossRewards` in `app/battle/pve_worldboss.go`. | Implemented `ValidateWorldBossMetaRequest`, `EncodeWorldBossMetadataPacket`, `SyncWorldBoss`, `DeliverWorldBossRewards`, and wired `C350`/`C556`/`C557`/`C60002` + `C165` delivery in `lobby/handler.go`. |

## Function map

| Python | Go | Status | Notes |
|---|---|---|---|
| `world_boss_store.poll` / `advance` / `close` | `NewWorldBossRound`, `ShouldCloseWorldBossRound`, `CloseWorldBossRound`, `ShouldStartNextWorldBossRound`, `PollOrAdvanceWorldBossRound` | match | 1800s round, 60s intermission, thousandth HP (`10_000_000_000`), `closed = min(now, end_ms)`, `DisplayHP()` ceiling `(hp+999)/1000`. |
| `world_boss_store.ranking` / `packets` | `RankWorldBossContributions`, `WorldBossStatePacket`, `WorldBossBoardPacket`, `SyncWorldBoss` | match | `S1951` (12B) and `S1952` (26B header + top 10 entries) match Python `struct.pack` byte-for-byte. |
| `world_boss_store.validate_meta_request` / `metadata` | `ValidateWorldBossMetaRequest`, `EncodeWorldBossMetadataPacket`, `SyncWorldBoss` | match | `C60002` (`[0x01]`) -> `S60003` (`<H` + JSON) with `rewardStatus` and `pending_rounds`. |
| `world_boss_store.deliver` | `DeliverWorldBossRewards` | match | Atomic tx delivers `PvERewardV3Items` into container 3, marks `MarkWorldBossRewardDelivered`, emits `S1100` + `S1017`. |
| `world_boss_mode.install` | `InstallWorldBossArena`, `AttachWorldBossArena` | match | `ready = now+3000`, point 1 at `ready+1000`, points 33/37 at `ready+10000`, boss `CycleAt = ready+9000`. |
| `world_boss_mode.death` (minion) | `WorldBossArenaState.OnMinionDeath` | match | Drops template `483` for 12s; non-summoned minions schedule respawn in 10s. |
| `world_boss_mode.tick` (drops & spawns) | `TickDrops`, `TickDropsWithStasis`, `TickSpawns` | match | Pickup radius 60, `playerAlive && !playerInStasis && Energy < 8`, expiry 12s. |
| `world_boss_mode.collect_energy` / `clear_energy` / `energy_level` | `CollectEnergy`, `ClearEnergy`, `EnergyLevel` | match | Max 8 stacks, 120s duration, `EnergyLevel` capped at 7 for flat bonus `[0, 400, 600, 800, 1000, 1500, 2000, 2500]`. |
| `world_boss_mode.cast_energy` / `player_event` | `WorldBossArenaState.CastBeam`, `worldBossPlayerBehavior.Cast` | match | `pycompat.Round` 1000px ray, 3530ms duration, 30 pulses x 10,000 true dmg in 1000x144 strip. |
| `world_boss_mode.record_hp` | `WorldBossArenaState.RecordDamage` | match | Accumulates thousandths while `!Finished`. |
| `world_boss_mode.finish` | `WorldBossFinishPacket`, `FinishWorldBossArena` | match | `S1707` (`<IIIII`) + `clear_energy` + state freeze. |
| `world_boss_mode.WorldBossNpc` / `special` / `_event` | `WorldBossNpcBehavior`, `SpawnWorldBossNpc` | match | `CCImmune`, `HealBlocked`, 5% true-dmg + `10200921` burn, minion 10% melee `1020098`, 5-phase Quake/Laser/Summon/Hole/Weak, `ShiftDeadlines`. |
| MathScript 30..33 | `CalculateWorldBossSettlementReward` | extra-in-go | Implements rank/killer chip+medal formula (`m5_diff_test.go`). |

## Cross-package callers/callees audit

- **Callers in `app/battle/pve_worldboss.go`**:
  - `StartWorldBossMatch` calls `EnterWorldBossMatch`, `modes.AttachWorldBossArena`, and `SettleWorldBossMatch` on `OnFinish`.
  - `PollOrAdvanceWorldBossRound` calls `ShouldCloseWorldBossRound`, `CloseWorldBossRound`, `ShouldStartNextWorldBossRound` with `FOR UPDATE`.
  - `SyncWorldBoss` calls `ListWorldBossContributions`, `WorldBossStatePacket`, `WorldBossBoardPacket`, and `EncodeWorldBossMetadataPacket`.
  - `DeliverWorldBossRewards` calls `MarkWorldBossRewardDelivered` and grants `PvERewardV3Items` into container 3 inside one Postgres transaction.
- **Callers in `app/lobby/handler.go`**:
  - `MsgCFinalSync` (`C165`) calls `battle.DeliverWorldBossRewards`.
  - `C350` calls `s.battleMgr.StartWorldBossMatch` and sends `S1705` (Map `40002`, `roomType=7`).
  - `C556`/`C557` calls `battle.SyncWorldBoss` + `battle.DeliverWorldBossRewards` and sends `S1951`/`S1952`.
  - `C60002` validates payload with `modes.ValidateWorldBossMetaRequest` and sends `S1951`/`S1952`/`S60003`.
- **Deadlines & `ShiftAll`**: `ValidateNoUnregisteredTimeFields` passes on `WorldBossArenaState`, `WorldBossRound`, `WorldBossContribution`, and `WorldBossNpcBehavior`; `ShiftDeadlines` shifts `Spawns`, `Drops`, `LifeEndAt`, and `NoticeAt` safely without stale slice pointers.

## Known Python bugs ported faithfully

- `world_boss_store.py:71` (`CloseWorldBossRound`) clamps `closed = min(now, end_ms)` and preserves remaining `hp` in storage on timeout while `DisplayHP()` (`S1952`) returns `0` whenever `closed_ms != nil`.
- `world_boss_mode.py:234` rounds the 1000px energy beam destination coordinates with Python `round()` (banker's half-to-even), reproduced via `pycompat.Round` in `CastBeam`.

## Python-oracle verification

- Verified `S1951` (12B), `S1952` (26B header + variable entries), `S1707` (20B), and `S60003` (`<H` + JSON) against Python `struct.pack` and `json.dumps` outputs.
- Verified `WorldBossNpc` immunities, 5-phase rotation, 30s summoned minion expiry, 30-pulse `1020099` beam, and `ShiftAll` against `world_boss_mode.py`.

## Tests added / run

- `server-go/internal/domain/modes/world_boss_npc_test.go`: `TestWorldBossNpcImmunitiesBasicAndPhases`, `TestWorldBossEnergyBeamAndShiftDeadlines`, `TestWorldBossMetaAndBuyThewPythonOracle`.
- `server-go/internal/app/battle/pve_worldboss_test.go`: `TestSyncAndDeliverWorldBossRewards`, `TestStartWorldBossMatchLiveArena`, `TestWorldBossRoundLifecycleAndADR0004`, `TestWorldBossLateSettlementAfterRoundExpiryDoesNotCreditDamage`.
- `server-go/internal/app/lobby/lobby_integration_test.go`: `TestLobbyWorldBossAndBuyThewEndToEnd`.
- Verified with `cd server-go && go test -race -count=1 ./internal/domain/modes/... ./internal/app/battle/... ./internal/app/lobby/...`.
