# Parity review: rooms_hub

- Python: `server/app/lobby/multiplayer_gate.py`, `server/app/lobby/multiplayer_rooms.py`, `server/app/lobby/multiplayer_battle.py`, `server/app/lobby/ranked_matches.py`
- Go: `server-go/internal/app/rooms/hub.go`, `server-go/internal/app/rooms/barrier.go`, `server-go/internal/app/rooms/prebattle.go`, `server-go/internal/app/rooms/protocol_v1.go`, `server-go/internal/app/rooms/types.go`, `server-go/internal/app/battle/ranked_commit.go`, `server-go/internal/domain/ranked/ranked.go`
- Date: 2026-11-24
- Status: verified

## Findings
No Go logic bugs or Python-oracle parity discrepancies found across the 4 layers (`Entry/Wire`, `Contract/Dispatch`, `State/Timing`, `Outbound/Wiring`).

## Function map

| Python (`server/app/lobby/`) | Go (`server-go/internal/`) | Status | Notes |
|---|---|---|---|
| `multiplayer_rooms.py:decode_request` / `validate_request` | `app/rooms/protocol_v1.go:DecodeRoomsV1Request` | `match` | Strict `<H` length, duplicate-key rejection, strict int (no floats), exact 17-action field matrix |
| `multiplayer_rooms.py:encode_reply` | `app/rooms/protocol_v1.go:EncodeRoomsV1Reply` | `match` | Encodes `RoomsV1Reply` as S60007 frame |
| `multiplayer_rooms.py:RoomHub.register` / `unregister` / `update_peer` / `update_waiting_player` | `app/rooms/hub.go:Hub.Register` / `Unregister` / `UpdatePeer` / `UpdateWaitingPlayer` | `match` | Preserves match-selected tank on reconnect/refresh outside `waiting`; resets readiness on waiting loadout update |
| `multiplayer_rooms.py:RoomHub.create` / `join` / `leave` / `detach` / `close_room` / `list_rooms` | `app/rooms/hub.go:Hub.Create` / `Join` / `Leave` / `Detach` / `DetachIfDisconnected` / `CloseRoom` / `ListRooms` | `match` | Sorted room list; `DetachIfDisconnected` guards against race with concurrent reconnect |
| `multiplayer_rooms.py:RoomHub.command` / `_room_action` / `_invite` / `_invitation_action` | `app/rooms/hub.go:Hub.Command` / `roomActionLocked` / `inviteLocked` / `invitationActionLocked` | `match` | Per-peer `request_id` + canonical digest idempotency cache (size 64) |
| `multiplayer_rooms.py:RoomHub.enqueue_rank` / `cancel_rank` / `claim_rank_groups` / `create_ranked` / `release_rank_group` | `app/rooms/hub.go:Hub.EnqueueRank` / `CancelRank` / `ClaimRankGroups` / `CreateRanked` / `ReleaseRankGroup` | `match` | FIFO pair matching + 5s solo fallback; ADR-0008 ELO-derived `BotAICamps` enforced per camp |
| `multiplayer_rooms.py:RoomHub.begin_selection` / `select` / `lock` / `Sweep` | `app/rooms/prebattle.go:BeginSelection` / `SelectTank` / `RefreshSelectingTank` / `LockSelection` / `RestorePrimaryTank` | `match` | C215 `<IIIB` + trailing zero check; match-scoped `MatchTankUUID` never overwrites `SelectedTankUUID` |
| `multiplayer_rooms.py` / `multiplayer_battle.py` loading & end barrier | `app/rooms/barrier.go:ReportLoadProgress` / `MarkSceneReady` / `EndBattle` | `match` | `OnBarrierOpen` invoked outside `h.mu`; idempotent C552; `EndBattle` drops disconnected peers & restores primary tank |
| `ranked_matches.py` domain math & S85 | `domain/ranked/ranked.go` (`SeasonNumber`, `SeasonBounds`, `SectionForRating`, `NextRating`, `BotSeedRating`, `AIPolicyForRating`, `EncodeRankUpdatePackets`) | `match` | 17 tiers, UTC+7 anchor, +150/-15/0 clamped `[1000, 32767]`, Diamond+ (`type >= 5`) -> `elite_v1` |
| `ranked_matches.py:settle_shared` / `brief` / `rank_list` / `maintain` | `app/battle/ranked_commit.go:SettleSharedMatch` / `GetRankBrief` / `GetLeaderboard` / `MaintainSeasonsTx` | `match` | Single Postgres tx, ascending `profile_id` lock order, `FOR UPDATE` on `rank_entries`, idempotent `match_history`, top-10 human Challenger promotion |

## Cross-package callers/callees audit
- **Callers of `app/rooms`**: `internal/app/lobby/handler.go` and `internal/app/lobby/rooms_bridge.go` wire `Hub` lifecycle (`Register`, `Unregister`, `Command`, `BeginSelection`, `SelectTank`, `RefreshSelectingTank`, `LockSelection`, `ReportLoadProgress`, `MarkSceneReady`, `EndBattle`, `ClaimRankGroups`, `CreateRanked`, `ReleaseRankGroup`, `Sweep`, `DetachIfDisconnected`, `DrainEvents`, `RoomFor`).
- **Callers of `app/battle/ranked_commit.go`**: `SettleSharedMatch` is called by `internal/app/battle/shared.go`; `GetRankBrief` is called by `internal/app/lobby/handler.go` and `internal/app/lobby/rooms_bridge.go`.
- **Callers of `domain/ranked`**: `app/rooms`, `app/battle`, `app/lobby`.
- No dead code or bypassed guards found. `OnBarrierOpen` is invoked after releasing `Hub.mu`.

## Python-oracle verification
- `protocol_v1.go` & `prebattle.go`: C215, S1721, S1727, S1728 byte layouts and strict JSON validation match `multiplayer_rooms.py` and `prebattle_selection.py` golden bytes in `TestPrebattleOraclePacketBytesAndLifecycle` and `TestDecodeRoomsV1StrictValidation`.
- `ranked.go`: All 17 sections, UTC+7 season math, ELO deltas/clamping, bot seed ratings, PRO V3 threshold (`>= 1600`), and S85 7-byte packets match `ranked_matches.py`.
- `ranked_commit.go`: Real-Postgres tests verify atomic settlement, concurrent duplicate replay idempotency, 20-entry `match_history` pruning, and top-10 human-only Challenger promotion.

## Tests added / run
- `cd server-go && go test -race ./internal/app/rooms/... ./internal/domain/ranked/...` — PASS (`rooms` 1.017s, `ranked` 1.013s)
- `cd server-go && go test -race ./internal/app/battle/... -run "TestSettleSharedMatch|TestMatchHistoryPruning"` — PASS (`battle` 3.837s)
