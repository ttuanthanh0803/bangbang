# Parity review: tcp_bridge

- Python: `server/adapters/tcp/sixcube_server.py`, `server/adapters/tcp/sixcube_packets.py`, `server/adapters/tcp/policy.py`
- Go: `server-go/internal/transport/tcpbridge/server.go`, `server-go/internal/protocol/codec.go`, `server-go/internal/protocol/frame.go`, `server-go/internal/protocol/packets.go`
- Date: 2026-11-24
- Status: verified

## Findings

No Go logic bugs or Python-oracle parity discrepancies found in `tcp_bridge` (`server-go/internal/transport/tcpbridge/server.go`, `server-go/internal/protocol/codec.go`, `server-go/internal/protocol/frame.go`, `server-go/internal/protocol/packets.go`).

- **Layer 1 (Entry & Wire)**:
  - Flash socket policy XML (`flashPolicyResponse`) matches `server/adapters/tcp/policy.py::POLICY` byte-for-byte, including the trailing `\x00`.
  - Pre-handshake 60ms `<policy-file-request` probe (including split writes) and post-handshake in-band `<policy-file-request` handling match `sixcube_server.py`. Frames whose little-endian length starts with `<p` (e.g. `0x703c` = 28732 bytes) are distinguished from `<policy-file-request` and decoded normally.
  - 2-byte `CNetConnection` handshake (`0x00, 0x00`) is sent before entering the frame loop, and any pre-handshake non-policy bytes are replayed via `io.MultiReader`.
  - Sixcube `<HHI` 8-byte header framing (`EncodeFrame`, `AppendFrame`, `EncodeBatch`, `StreamDecoder.Feed`) and little-endian `Reader`/`Writer` codecs (`codec.go`) match `sixcube_packets.py::_frame` and `_pstr`.
  - Standard packet builders (`EncodeVersionOK`, `EncodeAuthOK`, `EncodeAuthError`, `EncodeServerList`, `EncodeTick`, `EncodeCharPickApproved`, `EncodeChatConnected`, `EncodeTip`, `EncodeHallDisplayList`, `EncodeGaragePayload`/`ParseGaragePayload`, `EncodeInventoryList`/`ParseInventoryList`) match Python `struct.pack` layouts.

- **Layer 2 (Contract & Dispatch)**:
  - Role identification on the first frame (`MsgCBind` 0x0036 -> `CHAT`, `MsgCVersionCheck` 0x0034 with `"curVersion"` or `MsgCLogin` 0x0033 -> `AUTH`, `MsgCVersionCheck`/`MsgCPing` -> `GATE`) matches `sixcube_server.py:895-904`.
  - `GATE` and `CHAT` bind (`MsgCBind` 0x0036) validates `gameToken` and `profileID` against `session.Cache.GetGameToken(gameToken, clk.Now())` and rejects mismatches with `S902` (`EncodeAuthError`) + connection close.
  - Unbound `GATE` connections reject any frame other than `MsgCVersionCheck` (52), `MsgCBind` (54), and `MsgCPing` (61), matching `sixcube_server.py:941-942`.
  - Validated frames are dispatched to `wsbridge.FrameHandler.HandleFrame` with `*wsbridge.GuardError` mapped to WebSocket close codes.

- **Layer 3 (State & Timing)**:
  - `Server` tracks active `*session.ClientSession` instances and cleanup callbacks under `s.mu`, invoking `RegisterCleanup` callbacks immediately if already disconnected or on `handleConn` exit, and supporting graceful `CloseAll()`.
  - `tcpWSConn` enforces `DefaultIdleTimeout` (90s) on reads and `DefaultWriteTimeout` (10s) on writes.

- **Layer 4 (Outbound & Wiring)**:
  - `tcpbridge.NewServer`, `Serve`, `ServePolicy`, `HasSession`, `RegisterCleanup`, and `CloseAll` are all wired in `server-go/internal/bootstrap/bootstrap.go`.

## Function map

| Python oracle | Go implementation | Status |
|---|---|---|
| `policy.py::_serve`, `_one`, `POLICY` | `tcpbridge/server.go::ServePolicy`, `handlePolicyConn`, `flashPolicyResponse` | Parity OK |
| `sixcube_server.py::_client_handler` (probe, handshake, role, bind, guard) | `tcpbridge/server.go::Server.handleConn`, `tcpWSConn` | Parity OK |
| `sixcube_server.py::_serve` | `tcpbridge/server.go::Server.Serve`, `CloseAll` | Parity OK |
| `sixcube_server.py::_pop_frames` | `protocol/frame.go::StreamDecoder.Feed` | Parity OK |
| `sixcube_packets.py::_frame` | `protocol/frame.go::EncodeFrame`, `AppendFrame`, `EncodeBatch` | Parity OK |
| `sixcube_packets.py::_pstr` | `protocol/codec.go::Reader`, `Writer` | Parity OK |
| `sixcube_packets.py::make_tick`, `build_server_list`, `make_hall_display_list` | `protocol/packets.go::EncodeTick`, `EncodeServerList`, `EncodeHallDisplayList` | Parity OK |
| `storage_import.py::garage_payload`, `inventory.py::list_payload` | `protocol/packets.go::EncodeGaragePayload`, `ParseGaragePayload`, `EncodeInventoryList`, `ParseInventoryList` | Parity OK |

## Cross-package callers/callees audit

- **Callers of `tcpbridge`**: `server-go/internal/bootstrap/bootstrap.go` instantiates `tcpbridge.NewServer(cache, lobbySvc, clk, logger)`, wires `lobbySvc.SetSessionCleanupRegistrar` to route cleanup hooks via `tcpServer.HasSession` / `tcpServer.RegisterCleanup`, runs `tcpServer.Serve` and `tcpbridge.ServePolicy`, and calls `tcpServer.CloseAll()` on shutdown.
- **Callees of `tcpbridge`**: `session.Cache.GetGameToken`, `session.NewClientSession`, `wsbridge.FrameHandler.HandleFrame` (implemented by `lobby.Service`), `protocol` codecs/frames/messages, `clock.Clock`.

## Python-oracle verification

- `server-go/internal/protocol/protocol_test.go::TestStandardPacketsMatchGoldenWireShapes` verifies exact hex-encoded Python `struct.pack` golden vectors for `S903`, `S901`, `S902`, `S906`, `S1003`, `S1008`, `S3500`, `S1501`, `S1150`, `S1100`, etc.
- `server-go/internal/protocol/rooms_test.go::TestRoomPacketsPythonOracleBytes` verifies exact Python oracle bytes for room/prebattle packets (`S1724`, `S1700`, `S1701`, `S1704`, `S1705`, `S1707`, `S1709`, `S1711`, `S1721`, `S1727`, `S1728`, `S1017`).
- `server-go/internal/transport/tcpbridge/server_test.go` verifies policy server, AUTH/GATE/CHAT role routing, token bind + mismatch rejection, `0x703c` length collision avoidance, unbound GATE rejection, split `<policy-file-request/>\x00` probe, sticky/partial frames, and `CloseAll()`.

## Tests added / run

- Read-only audit; no files modified or tests added.
- Executed `go test -v ./internal/transport/tcpbridge/... ./internal/protocol/...`: all 9 tests passed (`PASS`).

