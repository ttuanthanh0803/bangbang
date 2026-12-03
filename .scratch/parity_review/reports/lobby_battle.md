# Parity review: lobby_battle

- Python: `server/app/lobby/multiplayer_rooms.py`
- Go: `server-go/internal/app/rooms/hub.go`
- Date: 2026-11-24
- Status: verified

- **Unit**: `lobby_battle` (`server/app/lobby/multiplayer_rooms.py` -> `server-go/internal/app/rooms/`)
- **Verdict**: `clean`
- **Tests**: `go test -v -race ./internal/app/rooms/...` (6/6 PASS) and `go test -race ./internal/app/lobby/...` (PASS)

## Findings

No Go logic bugs or parity blockers found in `server-go/internal/app/rooms/`.

*(Minor non-blocking observation: `OnlinePeerView.RoomID` and `InviteView.Camp` use `omitempty` in Go JSON tags whereas Python emits `null` when absent; no functional impact on rooms-v1 clients.)*

## Function map

| Python (`multiplayer_rooms.py`) | Go (`internal/app/rooms/`) | Status | Notes |
|---|---|---|---|
| `validate_request`, `decode_request` | `DecodeRoomsV1Request` (`protocol_v1.go`) | match | Strict `<H` framing, duplicate-key rejection, strict int check (rejects `1.0`), exact field allowlists & ranges |
| `encode_reply`, `reply_packet` | `EncodeRoomsV1Reply` (`protocol_v1.go`) | match | `MsgSRoomsV1Reply` (60007), 60000B max |
| `RoomHub.register` | `Hub.Register` (`hub.go`) | match | Preserves match-selected tank on reconnect in `PhaseSelecting`/`PhaseLoading`/`PhaseBattle` and resets `graceReported` for offline peers |
| `RoomHub.update_peer` | `Hub.UpdatePeer` (`hub.go`) | match | Preserves match tank during active phases while refreshing non-tank metadata |
| `RoomHub.update_waiting_player` | `Hub.UpdateWaitingPlayer` (`hub.go`) | match | Commits garage/loadout change in `PhaseWaiting` and resets readiness |
| `RoomHub.unregister` | `Hub.Unregister` (`hub.go`) | match | Drops waiting members; preserves seat with `disconnectedAt` grace in active phases |
| `RoomHub.create`, `RoomHub.join`, `RoomHub.leave` | `Hub.Create`, `Hub.Join`, `Hub.Leave` (`hub.go`) | match | 6-digit room codes, camp balancing, bot replacement, owner transfer by `(joined, slot)` |
| `RoomHub.detach`, `RoomHub.close_room` | `Hub.Detach`, `Hub.DetachIfDisconnected`, `Hub.CloseRoom` (`hub.go`) | match | Dissolves ranked waiting/selecting rooms; `DetachIfDisconnected` prevents Sweep/WS-reconnect race |
| `RoomHub._room_action`, `_invite`, `_invitation_action` | `roomActionLocked`, `inviteLocked`, `invitationActionLocked` (`hub.go`) | match | Revision checks, `ready`/`team`/`kick`/`remove_bot`/`add_bot`/`bot_policy`, 10-invite cap, 60s TTL |
| `RoomHub.enqueue_rank`, `cancel_rank`, `claim_rank_groups`, `create_ranked`, `release_rank_group` | `EnqueueRank`, `CancelRank`, `ClaimRankGroups`, `CreateRanked`, `ReleaseRankGroup` (`hub.go`) | match | FIFO pairing, 5s solo fallback, 30s reservation TTL, ADR-0008 per-camp ELO AI policy |
| `RoomHub.begin_selection`, `select`, `lock` | `ParsePrebattleSelect`, `BeginSelection`, `SelectTank`, `RefreshSelectingTank`, `LockSelection`, `RestorePrimaryTank` (`prebattle.go`) | match | C215 `<IIIB` + trailing zero check, match-scoped tank fields, 60s selection deadline -> `PhaseLoading` |
| `RoomHub.start_battle`, `end_battle` | `ReportLoadProgress`, `MarkSceneReady`, `openBarrierLocked`, `EndBattle` (`barrier.go`) | match | C605/C552 loading barrier, fires `OnBarrierOpen` outside `h.mu`, 20s loading timeout, `EndBattle` restores primary tanks & drops disconnected members |
| `RoomHub._sweep`, `snapshot`, `drain`, `command` | `Hub.Sweep`, `Hub.Snapshot`, `Hub.DrainEvents`, `Hub.Command` (`hub.go`) | match | Deterministic sorted snapshots, `MaxPeerEvents` (128) + `resync_required`, 64-entry `request_id` idempotency cache |

## Cross-package callers/callees audit

- **Callers (`server-go/internal/app/lobby/rooms_bridge.go`, `handler.go`)**:
  - All room/prebattle/battle opcodes (`C60006` -> `S60007`, `C600`, `C601`, `C602`, `C604`, `C605`, `C215`, `C216`, `C217`, `C218`, `C552`, `C506`/`C512`/`C513`, `C105`) are wired through `handleRoomFrame` and `handleHallDisplay`.
  - `SweepRooms` calls `s.roomHub.Sweep()`, handles `peer_grace_expired` (skipping detach when all humans are offline in an active battle so `SweepDisconnects` can abandon cleanly), calls `tryMatchRankGroups`, and flushes events via `flushRoomEvents`.
  - `handleBarrierOpen` is registered via `OnBarrierOpen`, invoked outside `Hub.mu`, starts the shared match via `s.battleMgr.StartSharedMatch`, and sends `S1709` + initial snapshot + `SceneUpdate` to connected humans.
  - `handleSharedMatchFinish` calls `CloseRoom` on abandoned matches or `EndBattle` on completed matches.
- **Callees**:
  - `internal/protocol` (`DecodeRoomsV1Payload`, `EncodeRoomsV1Frame`), `internal/domain/bots` (`EffectiveRoomSetup`, `AITanks`, `PolicyLegacy`, `PolicyElite`), `internal/domain/ranked` (`InitialRating`, `AIPolicyForRating`, `BotSeedRating`, `SectionForRating`), `internal/clock`, `internal/gamedata`. All deterministic and race-free.

## Python-oracle verification

- `TestDecodeRoomsV1StrictValidation` (`hub_test.go:30-77`): verifies strict JSON validation matching `multiplayer_rooms.py` (duplicate keys, float `1.0`, unknown fields, missing revision, invalid code/policy).
- `TestPrebattleOraclePacketBytesAndLifecycle` (`hub_test.go:346-473`): verifies exact Python `struct.pack` golden bytes for `C215`, `S1721`, `S1727`, `S1728`, plus `RefreshSelectingTank`, `RestorePrimaryTank`, and loading barrier opening on disconnect.
- `TestRoomLifecyclePrebattleSelectionAndLoadingBarrier`, `TestRankedMatchmakingELOInvariantAndTimeouts`, `TestDetachIfDisconnectedAndModeKey`, `TestPrebattleReconnectPreservesMatchTankAndTimeoutAdvancesToLoading` (`hub_test.go:79-344, 475-561`): verify full room lifecycle, idempotency, ADR-0008 ELO AI policy invariant, 60s selection timeout, 20s loading timeout, 5s ranked solo fallback, and 120s reconnect grace.

## Tests added / run

- Read-only audit: no files modified or tests added.
- Executed:
  - `cd server-go && go test -v -race ./internal/app/rooms/...` -> PASS (6 tests, 0 races)
  - `cd server-go && go test -race ./internal/app/lobby/...` -> PASS (0 races)
