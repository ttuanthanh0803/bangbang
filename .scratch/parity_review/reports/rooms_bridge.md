# Parity review: rooms_bridge

- Python: `server/app/lobby/multiplayer_gate.py`, `server/app/lobby/multiplayer_rooms.py`
- Go: `server-go/internal/app/lobby/rooms_bridge.go`
- Guideline: `docs/agents/parity-bug-hunting.md`
- Date: 2026-11-24
- Recommended Status: `verified`

## Findings

| # | Severity | Area | Python behaviour | Go behaviour | Fix |
|---|---|---|---|---|---|
| 1 | High | `SweepRooms` TOCTOU (`rooms_bridge.go:73`) | `peer_grace_expired` only tears down a seat that is still disconnected. | `SweepRooms` released `roomHub.mu` after `Sweep()`, then called `Detach(act.AccountID, "", "disconnected")`, which could detach a player who reconnected in the race window. | Added `Hub.DetachIfDisconnected` in `rooms/hub.go` and switched `SweepRooms` to call it. |
| 2 | High | `PhaseLoading` selection lock guard (`rooms_bridge.go`) | `multiplayer_gate.py:955` blocks tank edits once locked or loading. | `isSelectionLockedOrExpired` previously returned `false` once phase transitioned to `PhaseLoading`, allowing `C207` etc. during loading before `battleMgr` registered active match. | Updated `isSelectionLockedOrExpired` to return `true` for `PhaseLoading` and `PhaseBattle` as well as locked/expired `PhaseSelecting`. |
| 3 | Medium | `handleBarrierOpen` hardcoded `Mode` (`rooms_bridge.go:720`) | `multiplayer_battle.py` uses the room's configured mode (`pk_robo`, `death_city`, etc.). | `handleBarrierOpen` hardcoded `Mode: "pk_robo"` even when `RoomConfig` came from another mode in `bots.ModeMaps`. | Added `ModeKey` to `rooms.RoomConfig` (populated by `BuildBotSpecs`) and passed `res.Room.Config.ModeKey` in `handleBarrierOpen`. |
| 4 | Medium | `C600` solo PvE guard & `C509/C512/C613` retry (`rooms_bridge.go`) | `multiplayer_gate.py:829` rejects solo PvE `C600` (`type==4` or `map>=200`); `sixcube_server.py:1909` replies `S1017` on post-exit `C509/C512/C613` retries when room is nil. | `MsgCRoomCreate` created a casual PvP room for `type==4`/`map>=200`; `C509/C512/C613` returned `nil` when `!inRoom`. | Guarded `MsgCRoomCreate` against solo PvE payloads and emitted `S1017` on stale `C509/C512/C613` retries when not in active battle. |
| 5 | Low | `buildPeerProfile` `BoosterAttack` & `buildBriefSlices` sort (`rooms_bridge.go`) | `multiplayer_gate.py:152` populates `booster_attack` in `PlayerBrief` and sorts briefs stably by `object_id`. | `buildPeerProfile` left `BoosterAttack` as `0`; `buildBriefSlices` used an inline bubble sort. | Populated `BoosterAttack` via `economy.GetActiveBoosterScore` and switched `buildBriefSlices` to `slices.SortStableFunc`. |

## Function map

| Python | Go | Status | Notes |
|---|---|---|---|
| `MultiplayerGate._register` / `disconnect` | `rooms_bridge.go::registerPeerSession`, `unregisterPeerSession`, `ensureRegistered` | match | Tracks per-session generation; `unregisterPeerSession` notifies `battleMgr.DisconnectPlayer` and `roomHub.Unregister` outside `connMu`. |
| `MultiplayerGate._private` / `_public` | `rooms_bridge.go::buildPeerProfile`, `buildBriefSlices`, `serializeMemberBriefs` | match | Populates `MilitaryStar`, `ELO`, `ELOSection`, `BoosterAttack`, `ExternalID`; sorts briefs deterministically by 1-based `ObjectID`. |
| `MultiplayerGate._primary_tank` (`C200`) | `rooms_bridge.go::handleRoomFrame` (`MsgCPrimaryTank`) | match | Waiting-only check, updates `profiles.selected_tank_uuid` + `UpdateWaitingPlayer` + `S1151` frames. |
| `MultiplayerGate.handle` (`60006,600,601,602,603,605,607,610,611,613,614,215,509,512,552`) | `rooms_bridge.go::handleHallDisplay`, `handleRoomFrame` | match | Full casual/ranked room lifecycle, `C215`/`C614` prebattle, `C605`/`C552` loading barrier, `C509/C512/C613` exit/forfeit. |
| `MultiplayerGate.poll` + `battles.start` | `rooms_bridge.go::SweepRooms`, `handleBarrierOpen`, `flushRoomEventsWithOpts`, `maybeSendReconnectSnapshot` | match | Barrier callback starts `battleMgr.StartSharedMatch` outside `Hub.mu`; reconnect under 120s sends `S1705(enterType=1)` + battle snapshot; >120s grace forfeits & settles atomically. |

## Cross-package callers/callees audit

- Callers / wiring: `handler.go` routes all room/prebattle/battle-lifecycle opcodes into `rooms_bridge.go`, `bootstrap.go:257` invokes `SweepRooms` periodically, `wsbridge` cleanup invokes `unregisterPeerSession` on WS close. `rooms_bridge.go` wires `roomHub.OnBarrierOpen = s.handleBarrierOpen` and `battleMgr.Sink = s.deliverBattleFrames` / `OnSharedFinish = s.handleSharedMatchFinish`.
- Shared helpers / lifecycle hook order / no-op side-effects: `handleBarrierOpen` invokes `StartSharedMatch`, immediately marks any already-disconnected members via `battleMgr.DisconnectPlayer`, and delivers `LoadedRate` + `InitialSnapshotFor` + `SceneUpdate`. `flushRoomEventsWithOpts` suppresses redundant `S1701` (`room_left`) to the leaving actor while sending `S1017` (`ReturnLobby`) once.
- Concurrency (`-race` / tx): `connMu` is never held across `roomHub.*`, `battleMgr.*`, or `cs.Send`; `allPeerSessions` snapshots and sorts connected peers by `profileID` before draining events. Verified race-free under `go test -race`.

## Known Python bugs ported faithfully

- `MsgCBattleExitAfterEnd` (`C613`) silently no-ops when the battle is still active (`activeBattle == true`), matching `sixcube_server.py:1893` / `multiplayer_gate.py:942`, and sends `S1017` on post-exit retries when `!inRoom && !activeBattle`.
- `C603` (`MsgCRoomMap`) always echoes the authoritative room `MapID` (`S1704`) rather than allowing client-side map mutation.

## Python-oracle verification

- Verified against `multiplayer_gate.py` behaviors via full 2-account WebSocket integration tests:
  - `TestTwoAccountsFullRoomPrebattleAndLoadingBarrierViaWS` (create/join/ready/begin selection/C215/C614/C605/C552/S1586+S1550+S1551+S1561).
  - `TestTwoAccountsRankedMatchmakingPairAndELOInvariantViaWS` (rank queue pairing + ADR-0008 ELO AI policy + settlement).
  - `TestTwoAccountsWSReconnectUnder120s` (drop WS mid-battle, advance 60s < 120s, reconnect -> `S1705(enterType=1)` + `S1586/S1550/S1551/S1561` + live `C501` input).
  - `TestTwoAccountsWSRankedDisconnectOver120sForfeitsAndSettles` (drop WS, advance 121s > 120s -> `SweepRooms` forfeits, broadcasts `S1708` + `S85`, updates Postgres ELO atomically).

## Tests added / run

- Added `TestEconomyV1C60004AndLobbyGuardsE2EOverWebSocket` (`server-go/internal/app/lobby/lobby_integration_test.go`) verifying `BoosterAttack` update on `roomHub` peer and `C207` rejection once locked/loading.
- Executed `TestFullLobbyE2ERegisterLoginAuthGateChatAdminBuffAndLogoutPush`, `TestTwoAccountsWSReconnectUnder120s`, `TestTwoAccountsWSRankedDisconnectOver120sForfeitsAndSettles`, `TestTwoAccountsFullRoomPrebattleAndLoadingBarrierViaWS`, `TestTwoAccountsRankedMatchmakingPairAndELOInvariantViaWS`.
- Command run: `cd server-go && go test -race -count=1 -v ./internal/app/lobby/...` -> PASS (`ok github.com/bangbang/server-go/internal/app/lobby 21.319s`).
