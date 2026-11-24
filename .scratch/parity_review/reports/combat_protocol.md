# Parity review: combat_protocol

- Python: `server/domain/battle/combat_protocol.py`
- Go: `server-go/internal/domain/arena/packets.go`
- Date: 2026-11-24
- Status: verified

## Findings

No Go logic discrepancies or bugs found. All 4 layers (Entry & Wire, Contract & Dispatch, State & Timing, Outbound & Wiring) match the Python oracle (`server/domain/battle/combat_protocol.py` and `server/domain/battle/battle_participants.py:for_viewer`) and existing tests verify Python-oracle parity with golden `struct.pack` byte vectors.

## Function map

| Python (`server/domain/battle/combat_protocol.py`) | Go (`server-go/internal/domain/arena/packets.go`) | Status | Notes |
| --- | --- | --- | --- |
| `props` | `EncodeProps`, `DecodeProps`, `EncodeCooldownChg`, `DecodeCooldownChg` | Clean | `<IBbQQ` (22B), little-endian, signed `int8` count |
| `scene` | `EncodeSceneUpdate`, `DecodeSceneUpdate`, `SceneUpdate.IsEmpty` | Clean | 10-vector S1564 layout with empty 5th vector (`uint16(0)`) |
| `skill_event` | `EncodeSkillEvent`, `DecodeSkillEvent` | Clean | `<IIIhhhhBB` (22B), trailing constant `1` at byte 21 |
| `move_event` | `EncodeMoveEvent`, `DecodeMoveEvent` | Clean | `<IhhhBB` (12B), little-endian, signed `int16` coords/speed |
| `stop_move` | `EncodeStopMove`, `DecodeStopMove` | Clean | S1554 `<IIhh` (12B) |
| `team_space_cooldowns` | `TeamSpaceCooldowns` | Clean | Filters non-Space teammate S1572, applies `portrait()` (`count==0 && charge>end`), appends Space S1572 on S1550/S1551/S1552 |
| `immediate_positions` | `ImmediatePositions` | Clean | Splits `kind==5 && direction==8 && speed==0` into S1554 snaps, deduplicates consecutive identical S1554, preserves non-zero tail |
| `battle_participants.for_viewer` | `ForViewer` | Clean | Filters `ViewerID`/`ExcludeViewerID`/`CampID`, converts S1579→S1572, restricts untagged host-only packets (`1581,1585,1588,1590`) to ID 1, filters S1550 |
| Additional wire helpers (`1553, 1556, 1558, 1559, 1560, 1562, 1572, 1581, 1583, 1603, 1605`, `C501/C503/C510/C514`, `roundToInt16`) | `Encode*`/`Decode*`, `roundToInt16` | Clean | Verified against Python `struct.pack` golden vectors; `roundToInt16` uses `pycompat.Round` with `int16` clamping |

## Cross-package callers/callees audit

- **Production callers of encoders/decoders**: Widely used across `internal/domain/arena` (`actor.go`, `arena.go`, `guild_combat.go`, `robo_npc.go`), `internal/domain/tanks/*.go`, `internal/domain/modes/*.go`, and `internal/app/battle/*.go` (`shared.go`, `pve_worldboss.go`). `roundToInt16` is used in `actor.go` for `MoveEvent`, `FireEvent`, and `EncodeStopMove`.
- **Post-processor wiring**:
  - `ForViewer`: called in `internal/app/battle/shared.go` (initial snapshot, tick `OnPackets`, reconnect snapshot) and `internal/app/battle/pve_worldboss.go` (reconnect snapshot).
  - `TeamSpaceCooldowns` & `ImmediatePositions`: called via `arena.PresentPackets` (`internal/domain/arena/skin_effects.go`) in `shared.go`, `manager.go`, and `pve_worldboss.go` after `ForViewer`, matching Python's `for_viewer` → `present_packets` order.

## Python-oracle verification

- **Layer 1 (Entry & Wire)**: Byte sizes, field order, little-endianness, and signedness (`int8` count in `PropsInfo`, `int16` coords/speed in `MoveEvent`/`FireEvent`/`SkillEvent`/`StopMoveEvent`, `int32` in `ValueEvent`/`AttrSyncEvent`/`CombatTextEvent`) match Python `struct.pack` formats. `TestPythonStructPackGoldenVectors` verifies exact byte-for-byte parity against Python-packed hex vectors.
- **Layer 2 (Contract & Dispatch)**: Guard ordering in `ForViewer`, `ImmediatePositions`, and `TeamSpaceCooldowns` matches Python (`ViewerID`/`ExcludeViewerID`/`CampID` checks, `len(payload)` bounds checks returning `ErrInvalidInputPayload`).
- **Layer 3 (State & Timing)**: `roundToInt16` uses `pycompat.Round` for Python banker's rounding; `TeamSpaceCooldowns` uses `a.NowMS()` and `a.ActorsInOrder()` deterministic iteration.
- **Layer 4 (Outbound & Wiring)**: All encoders, decoders, and post-processors have active production callers; `ForViewer` → `PresentPackets` (`TeamSpaceCooldowns` → `ImmediatePositions` → `TranslateSkinPackets`) is wired across solo, shared, and PVE/WorldBoss battle loops.

## Tests added / run

Read-only audit (no tests added). Executed existing Go test suites:
- `go test -v ./internal/domain/arena/... -run "TestPropsAndCooldownChgParity|TestBinaryFramingRoundtrips|TestSceneUpdateFullRoundtrip|TestImmediatePositionsParityWithPython|TestTeamSpaceCooldownsParityWithPython|TestPythonStructPackGoldenVectors|TestForViewerParityWithPython"` — PASS (`0.613s`)
- `go test ./internal/domain/arena/...` — PASS (`12.744s`)
