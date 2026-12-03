# Parity review: prebattle_selection

- Python: `server/domain/battle/prebattle_selection.py`
- Go: `server-go/internal/app/rooms/prebattle.go`, `server-go/internal/app/rooms/hub.go`, `server-go/internal/protocol/rooms.go`
- Guideline: `docs/agents/parity-bug-hunting.md`
- Date: 2026-11-24
- Recommended Status: `verified`

## Findings

| # | Severity | Area | Python behaviour | Go behaviour | Fix |
|---|---|---|---|---|---|
| 1 | Medium | Reconnect during `PhaseSelecting` (`hub.go:246`) | `MultiplayerGate` preserves `match_tank_uuid` and match-selected tank fields across socket reconnects in prebattle. | `Hub.Register` only skipped copying `peer.profile` to `s.profile` when `room.phase != PhaseWaiting`, leaving `peer.profile.MatchTankUUID` reset to the DB primary profile so `RefreshSelectingTank` lost the selected match tank after reconnect. | Updated `Hub.Register` (`hub.go:246-260`) to restore match-selected tank fields from `s.profile` onto `peer.profile` when `room.phase != PhaseWaiting`. |

## Function map

| Python | Go | Status | Notes |
|---|---|---|---|
| `prebattle_selection.SELECT_SECONDS` (`60`) | `rooms/types.go::DefaultSelectTimeout` (`60 * time.Second`) | match | Enforced via `room.selectionDeadline = now.Add(h.selectTimeout)` and `Sweep()` transition to `PhaseLoading`. |
| `prebattle_selection.use_tank` | `rooms/prebattle.go::SelectTank`, `RefreshSelectingTank` | match | Mutates only match-scoped fields (`TankID`, `TankLevel`, `TankStrength`, `ExternalID`, `HaloID`, `SkinFrameType`, `MatchTankUUID`), never `SelectedTankUUID`. |
| `prebattle_selection.begin` | `rooms/prebattle.go::BeginSelection`, `startSelectionLocked` | match | Restores primary tank, sets `MatchTankUUID = SelectedTankUUID`, assigns deterministic runtime IDs, starts 60s `PhaseSelecting`. |
| `prebattle_selection.restore_primary` | `rooms/prebattle.go::RestorePrimaryTank`, `hub.go::restorePeerPrimaryLocked` | match | Restores primary tank fields and clears `MatchTankUUID` on leave/end/abandon. |
| `prebattle_selection.select` | `rooms/prebattle.go::ParsePrebattleSelect`, `SelectTank` | match | Unpacks `<IIIB`, rejects `len < 13` or trailing non-zero bytes, checks `room_id`/`room_type`/`container == 0`/supported/owned. |
| `prebattle_selection.pair_payload` | `protocol/rooms.go::EncodePrebattlePair`, `lobby/rooms_bridge.go::sendPrebattlePair` | match | Exact `<IIBH` + char_data + `<H` + locked_ids + `<I` ceil remaining seconds. |
| `prebattle_selection.selected_payload` | `protocol/rooms.go::EncodePrebattleSelected`, `EncodePrebattleLocked` | match | Exact `<6I` (`S1727`) and `<III` (`S1728`). |

## Cross-package callers/callees audit

- Callers / wiring: `lobby/rooms_bridge.go` routes `MsgCPrebattleSelect` (`C215`) -> `roomHub.SelectTank`, `MsgCPrebattleLock` (`C614`) -> `roomHub.LockSelection`, `MsgCPrebattleCancel` -> `roomHub.Detach`, and `RefreshSelectingTank` on `C60004` upgrades during `PhaseSelecting`. `hub.Sweep` checks `selectionDeadline` and advances to `PhaseLoading` when 60s expires.
- Shared helpers / lifecycle hook order / no-op side-effects: `SelectTank` never mutates `SelectedTankUUID` or Postgres `profiles.selected_tank_uuid`; `LockSelection` transitions `PhaseSelecting` -> `PhaseLoading` once all human seats are locked (or deadline elapsed).
- Concurrency (`-race` / tx): `Hub.mu` protects all selection state; `Lobby` calls `roomHub` outside `connMu`. Verified race-free under `go test -race`.

## Known Python bugs ported faithfully

- `C215` permits zero-padded payloads (`len >= 13`) while rejecting any trailing non-zero bytes (`any(payload[13:])`), matching `prebattle_selection.py:40`.

## Python-oracle verification

- Exact `struct.pack` byte checks in `TestPrebattleSelectionWireBytesAndRefresh` (`hub_test.go:347-377`):
  - `C215` valid (`a1860100939698000000000002`), zero-padded (`a1860100939698000000000002000000`), and trailing non-zero rejection (`a18601009396980000000000020001`).
  - `S1721` (`EncodePrebattlePair`), `S1727` (`EncodePrebattleSelected`), `S1728` (`EncodePrebattleLocked`).
- Reconnect + 60s timeout verified in `TestPrebattleReconnectPreservesMatchTankAndTimeoutAdvancesToLoading`.
- Full WebSocket E2E verified in `TestTwoAccountsFullRoomPrebattleAndLoadingBarrierViaWS`.

## Tests added / run

- Added `TestPrebattleReconnectPreservesMatchTankAndTimeoutAdvancesToLoading` in `server-go/internal/app/rooms/hub_test.go`.
- Command run: `cd server-go && go test -race -count=1 ./internal/app/rooms/...` -> PASS (`ok github.com/bangbang/server-go/internal/app/rooms 1.016s`).
