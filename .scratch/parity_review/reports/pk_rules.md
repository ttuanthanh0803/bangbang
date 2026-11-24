# Parity review: pk_rules

- Python: `server/domain/modes/pk_rules.py`, `server/domain/battle/battle_entry.py`
- Go: `server-go/internal/domain/modes/pk_rules.go`, `server-go/internal/domain/modes/entry_snapshot.go`, `server-go/internal/domain/modes/mode_actors.go`, `server-go/internal/app/battle/shared.go`
- Guideline: `docs/agents/parity-bug-hunting.md`
- Date: 2026-11-24
- Recommended Status: `verified`

## Findings

| # | Severity | Area | Python behaviour | Go behaviour | Fix |
|---|---|---|---|---|---|
| 1 | High | `pk_rules.go:ScorePackets` (Death Mode 30/40) | `pk_rules.py:107-113` returns `[S1733, S1736 alive_packet, S1561]` (3 packets). | Returned only `[S1733, S1561]`. | Added `S1736` (`DeathAlivePacket`) to `ScorePackets` for Death Mode maps 30 & 40. |
| 2 | Medium | `pk_rules.go:RecordStructureHP` | `pk_rules.py:22` filters `target.info.get('base') or target.info.get('map_turret')`. | Only checked `!target.IsNPC`. | Added `isBaseOrTurret(target)` guard (`Name == "base" \|\| "map_turret"` or `Stats["base"] == "1" \|\| Stats["map_turret"] == "1"`). |
| 3 | Medium | `pk_rules.go:OnDeath` NPC filter & `skillID` fallback | `pk_rules.py:130-136` allows only `(robo, mascot, totem)` among NPCs; `pk_rules.py:198-207` resolves `1000114` (electric_tower), `1000062` (map_spider), `shot_skill` (robo), or `TankBaseTemplate_table.xml[nBullet]`. | Allowed any NPC on maps 17/18; `skillID == 0` only used `killer.BasicSkillID`. | Added explicit `mascot`/`totem` & `!isBaseOrTurret` / `!map_object` guards on maps 17/18 and full `skillID == 0` fallback. |
| 4 | High | `pk_rules.go:Finish` Map 70 Escort tie-break & `app/battle/shared.go` winner | `pk_rules.py:253-261` resolves Map 70 winner from `escort_mode.progress(cart, now)` and Base winner from HP ratio without falling back to kills; `killTarget` only applies to standard PK maps. | `Finish()` lacked `EscortState` progress tie-break, Base draws fell back to `Scores`, and `shared.go:525` overwrote `sh.PK.Winner` with `res.WinnerCamp` from `arena.go`'s `campKills`. | Added `PKState.Escort`, `ResolveWinner`, and `FinishWithEscort` in `pk_rules.go`; updated `shared.go` to set `killTarget` only on `IsStandardPKMap(mapID)` and use `ResolveWinner` before `SettleSharedMatch` and `FinishWithEscort`. |
| 5 | Medium | `entry_snapshot.go:BuildEntrySnapshotWithRuntime` | `battle_entry.py:265-300` emits `S1556` (`static_packets`), `S1565` (`occupy_rules.snapshot`), `S1589` (`map_portals.snapshot`), `S1734` (`death_mode.round_packet`), and `S1558` intro locks. | `BuildEntrySnapshot` omitted live mode actor `S1556` snapshots. | Added `StaticModePackets` in `mode_actors.go` (covering static NPCs, robos, drops, and live `ModeSnapshotProvider` actors) and wired it into `BuildEntrySnapshotWithRuntime`. |
| 6 | Low | `entry_snapshot.go` sort stability | Deterministic cooldown list ordering. | Used `sort.Slice`. | Replaced with `sort.SliceStable`. |

## Function map

| Python | Go | Status | Notes |
|---|---|---|---|
| `pk_rules.initialize` | `NewPKState`, `DurationSeconds` | match | Exact map duration table (30/40: 150s, 12/14/50/70/169: 900s, 7/9/10/37/170: 600s, 18/34: 210s, default: 240s); skips NPCs/summons; registers `Begin`, `End`, `MatchStartedAt`. |
| `pk_rules.record_hp` | `PKState.RecordHP` | match | Uses `pycompat.Round`, credits `StatDamageTaken` (13) and `StatDamageDealt` (6), tracks `Contributors` with `AttackerGn`/`VictimGn` and registered `HitAt` deadline. |
| `pk_rules.record_structure_hp` | `PKState.RecordStructureHP` | match | Exact `apd.Decimal` sum rounded at `StatStructureDamage` [7], owner lookup for summons, `isBaseOrTurret` guard; wired in `app/battle/shared.go`. |
| `pk_rules.score_packets` | `PKState.ScorePackets`, `PKState.EncodeScoreboard` | match | `S1561` (`<H` + `<IH21iB` 91B/row), `S1710`/`S1731`/`S1733` (`<II` 8B), `S1736` (`<II` 8B) for maps 30/40, omitted camp score on base/escort maps. |
| `pk_rules.death` | `PKState.OnDeath`, `EncodeKillFeed` | match | Summon/NPC filtering, 5s assist window, 8s multi-kill window, streak/dead_streak/first_blood, `S1566` (`22+4*N` bytes), `ReachedTarget` & `ModeController` finish triggers. |
| `pk_rules.finish` | `PKState.Finish`, `PKState.FinishWithEscort`, `PKState.ResolveWinner` | match | Map 70 `EscortState` cart-progress tie-break, Base HP ratio (`apd.Decimal` `Quo`) winner, elapsed clamping, and `shared.go` winner resolution. |
| `pk_rules.settlement` | `PKState.EncodeSettlement`, `ComputeMVPAcctID` | match | `S1708` header (21B), row (126B), tail (41B+uuid), rational `(K+A)/max(1,D)` MVP (`big.Rat`), destroyer tie-break `(structDmg, dmgDealt, -id)` match byte-for-byte. |
| `pk_rules.static_packets` | `StaticPackets`, `StaticModePackets` | match | Type-3 static NPC `S1556`, living Robo NPCs, ground drops, and live mode actor `S1556` emission. |
| `battle_entry.entry_packets` / `_tank_info` | `BuildEntrySnapshotWithRuntime`, `EncodeTankInfo`, `buildSelfDataPacket` | match | `S1586`, `S1550` (`+S1560`), `S1551`, active `S1558`/`S1572`, `S1556`, `S1565`, `S1589`, `S1734`, intro locks, and scoreboards wired in `app/battle/shared.go`. |

## Cross-package callers/callees audit

- **Callers in `app/battle` (`shared.go`, `manager.go`, `ranked_commit.go`)**:
  - `shared.go` constructs `modes.NewPKState(ar, nowMS)`, `modes.InstallPKRuntime(ar, sh.PK, nowMS)`, and `modes.InstallModeActors(ar, sh.PK, sh.PKRuntime, nowMS)`.
  - `shared.go` wires `SetHPHook` -> `PK.RecordHP` + `PK.RecordStructureHP`, `SetDeathHook` -> `PK.OnDeath` + `modes.OnModeActorDeath`, and `SetTickHook` -> `sh.modeCtrl.Tick` (+ `botCtrl.Tick` when enabled).
  - `shared.go:finishSharedMatch` calls `sh.PK.ResolveWinner` and `sh.PK.FinishWithEscort`, ensuring objective mode winners (Base HP ratio, Escort cart progress, Occupy score, Death rounds, Cow score) are preserved for both `SettleSharedMatch` and `S1708`.
  - `shared.go:InitialSnapshotFor` and `ReconnectPlayer` call `modes.BuildEntrySnapshotWithRuntime`, emitting `S1556`, `S1565`, `S1589`, `S1734`, and `S1558` intro locks.
- **Deadlines & `ShiftAll` safety**:
  - `PKState` registers `Begin`, `End`, `MatchStartedAt`, `&rec.HitAt`, and `&mRec.KillAt` via `a.RegisterDeadline(...)`. `DurationMS` is tagged `arena:"non_deadline"`.

## Known Python bugs ported faithfully

- `pk_rules.py:375` passes `account(mvp)` twice in `S1708` tail (for both `mvp` and the 5th award slot), rather than a separate losing-MVP field; `EncodeSettlement` preserves this exact wire slot behavior.
- `pk_rules.py:38,82,87` rounds individual HP losses and structure totals using Python banker's rounding (`round()`); Go uses `pycompat.Round`.
- `pk_rules.py:166-168` suppresses assists on `uncredited_blast` map-object explosions while keeping `killer` attribution if applicable; `OnDeath` preserves `uncreditedBlast` flag.

## Python-oracle verification

- Generated exact `struct.pack` hex payloads in Python 3.12 (`<H`+`<IH21iB` for `S1561`, `<IIIhhBBBBH`+`<I` for `S1566`, `<IIIBBBhhH`+`2*<IIH21i4hi7B4H5B`+`<HffB7IH` for `S1708`, `<II` for `S1733`/`S1736`, `<IIIhhiBiIiH` for `S1556`) and verified `bytes.Equal` in Go tests.

## Tests added / run

- `TestPKGoldenBinaryAndStructureHPFilter` and `TestScorePacketsEscortAndDeathMode` in `server-go/internal/domain/modes/pk_rules_test.go`.
- `TestModeActorsGoldenS1556AndBombCartEscortTieBreak` in `server-go/internal/domain/modes/mode_actors_test.go` (verifying Python `struct.pack` 35-byte `S1556`, Map 70 `ResolveWinner` and `FinishWithEscort` cart-progress tie-break over kills, and `StaticModePackets`).
- Ran `cd server-go && go test -race -count=1 ./internal/domain/modes/... ./internal/app/battle/...` with `-race` enabled.
