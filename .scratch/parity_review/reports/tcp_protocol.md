# Parity review: tcp_protocol

- Python: `server/adapters/tcp/sixcube_packets.py`, `server/adapters/tcp/policy.py`
- Go: `server-go/internal/protocol/rooms.go`, `server-go/internal/protocol/messages.go`, `server-go/internal/protocol/economy.go`, `server-go/internal/protocol/progression.go`, `server-go/internal/protocol/social.go`, `server-go/internal/transport/tcpbridge/server.go`
- Date: 2026-11-24
- Status: verified

## Findings

No Go logic bugs or Python-oracle parity discrepancies found in `tcp_protocol` (`server-go/internal/protocol/{rooms,messages,economy,progression,social}.go` and `server-go/internal/transport/tcpbridge/server.go`).

- **Layer 1 (Entry & Wire)**: All Sixcube binary serializers, frame headers (`<HHI`), little-endian layouts, signed/unsigned field types (`ELO` as `int16`, `BattleGains` / `Count` / `SlotNo` / `Coin` / `Glory` / `Merit` as signed), length-prefixed UTF-8 strings (`<H`), 8-byte zero-padding trailer validation (`checkTrailerPadding`), and v1 JSON `<H`-prefixed envelopes (`C60000`/`S60001`, `C60006`/`S60007`, `C60008`/`S60009`) match Python `struct.pack` layouts byte-for-byte.
- **Layer 2 (Contract & Dispatch)**: `tcpbridge.Server` implements the 60ms `<policy-file-request` peek (preserving non-policy bytes via `io.MultiReader`), `0x00 0x00` `HandshakeBytes`, in-band policy detection without false-triggering on `0x703c`-length frames, `AUTH`/`GATE`/`CHAT` role classification, `MsgCBind` (C54) token+profile validation, and unbound `GATE` frame rejection (allowing only `52, 54, 61`) matching `server/adapters/tcp/sixcube_server.py`. `messages.go` `IsM8Message` and `IsAllowedMessage` cover the Python `html5_bridge.py` + `sixcube_server.py` opcodes (`603`, `560`, `661`, `664`, `667`, `70`, `671`, `673`–`676`).
- **Layer 3 (State & Timing)**: `EncodeCrystalLimit` normalizes negative `rolls % 5` via `((rolls % 5) + 5) % 5` matching Python modulo semantics. `EncodeGuildSkillList` and `EncodeGuildSkillSlots` sort map keys deterministically. `EncodeTick` encodes `<QI` (UTC ms, UTC sec).
- **Layer 4 (Outbound & Wiring)**: `tcpbridge.NewServer` and `tcpbridge.ServePolicy` are wired in `server-go/internal/bootstrap/bootstrap.go`. All encoders/decoders in `rooms.go`, `economy.go`, `progression.go`, `social.go`, and `messages.go` have active production callers in `internal/app/lobby`, `internal/app/rooms`, `internal/app/economy`, and `internal/transport/wsbridge`.

## Function map

| Python (`server/`) | Go (`server-go/`) | Status |
|---|---|---|
| `sixcube_packets.serialize_player_brief` | `protocol.SerializePlayerBrief` (`rooms.go`) | Parity verified |
| `sixcube_packets.serialize_other_brief` | `protocol.SerializeOtherBrief` (`rooms.go`) | Parity verified |
| `sixcube_packets.serialize_char_brief` | `protocol.SerializeCharBrief` (`rooms.go`) | Parity verified |
| `sixcube_packets.serialize_room_char_brief` | `protocol.SerializeRoomCharBrief` (`rooms.go`) | Parity verified |
| `sixcube_packets.serialize_room_config` | `protocol.SerializeRoomConfig` (`rooms.go`) | Parity verified |
| `sixcube_packets.serialize_room_info` | `protocol.SerializeRoomInfo` (`rooms.go`) | Parity verified |
| `sixcube_packets.make_enter_room_ok` | `protocol.EncodeEnterRoomOK` (`rooms.go`) | Parity verified |
| `sixcube_packets.make_room_op` | `protocol.EncodeRoomOp` (`rooms.go`) | Parity verified |
| `sixcube_packets.make_room_map` | `protocol.EncodeRoomMap` (`rooms.go`) | Parity verified |
| `sixcube_packets.make_start_game` | `protocol.EncodeStartGame` (`rooms.go`) | Parity verified |
| `sixcube_packets.make_loaded_rate` | `protocol.EncodeLoadedRate` (`rooms.go`) | Parity verified |
| `sixcube_packets.make_room_char_change` | `protocol.EncodeRoomCharChange` (`rooms.go`) | Parity verified |
| `prebattle_selection.{pair,selected,locked}_payload` | `protocol.EncodePrebattle{Pair,Selected,Locked}` (`rooms.go`) | Parity verified |
| `multiplayer_rooms` v1 envelope | `protocol.{EncodeRoomsV1Frame,DecodeRoomsV1Payload}` (`rooms.go`) | Parity verified |
| `html5_bridge.M8_MESSAGES` / `ALLOWED_MESSAGES` | `protocol.{IsM8Message,IsAllowedMessage}` (`messages.go`) | Parity verified |
| `cosmetic_shop` / `normal_shop` codecs | `protocol.{Encode*,Decode*}` (`economy.go`) | Parity verified |
| `crystals` / `boosters` / `garage` / `military_rank` codecs | `protocol.{Encode*,DecodePStringChecked,CheckTrailingZeroPadding}` (`progression.go`) | Parity verified |
| `guild_protocol` / `offline_mail` codecs | `protocol.{Encode*,DecodeMailV1Payload}` (`social.go`) | Parity verified |
| `policy.py` & `sixcube_server.py` TCP bridge | `tcpbridge.{ServePolicy,NewServer,Server.Serve}` (`tcpbridge/server.go`) | Parity verified |

## Cross-package callers/callees audit

- `tcpbridge.NewServer` / `tcpbridge.ServePolicy` -> called by `internal/bootstrap/bootstrap.go`.
- `tcpbridge.Server.handleConn` -> calls `session.Cache.GetGameToken`, `wsbridge.FrameHandler.HandleFrame`, `protocol.EncodeAuthError`, `protocol.HandshakeBytes`.
- `protocol.IsAllowedMessage` / `IsM8Message` / `Decode*V1Payload` -> called by `internal/transport/wsbridge/guard.go`.
- `protocol` room/economy/progression/social encoders & decoders -> called by `internal/app/lobby`, `internal/app/rooms`, `internal/app/economy`.

## Python-oracle verification

- `server-go/internal/protocol/protocol_test.go` (`TestStandardPacketsMatchGoldenWireShapes`) verifies exact Python `struct.pack` hex vectors for S903, S901, S902, S906, S1003, S1008, S3500, S1501, S1039, S1023, S85 (decorate & military star), S1153, S1160, S1103, S1104, S1056, S1106, S1045 (crystal positive/negative & guild), S1455, S1454, S1456, S1230, S1801, S1804, S1830, S1508, S1800, S1831, S1832, S1350, S1816, S1150, S1151, S1100.
- `server-go/internal/protocol/rooms_test.go` (`TestRoomPacketsPythonOracleBytes`) verifies exact Python `struct.pack` hex vectors for `PB`, `OB`, `CB`, `RCB`, `RCFG`, `RINFO`, S1724, S1700, S1701, S1704, S1705, S1707, S1709, S1711, S1721, S1727, S1728, S1017.
- `server-go/internal/transport/tcpbridge/server_test.go` verifies policy server, AUTH/GATE/CHAT routing, `0x703c` frame vs `<policy-file-request` disambiguation, unbound GATE rejection, split policy probe, sticky/partial frames, mismatched C54 profile rejection, and `CloseAll`.

## Tests added / run

- Read-only audit (no tests added).
- Ran `cd server-go && go test ./internal/protocol/... ./internal/transport/tcpbridge/...`: both packages passed (`internal/protocol` cached pass, `internal/transport/tcpbridge` `0.245s`).

