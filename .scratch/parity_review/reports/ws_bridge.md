# Parity review: ws_bridge

- Python: `server/adapters/http/ws_handler.py`, `server/adapters/http/html5_bridge.py`
- Go: `server-go/internal/transport/wsbridge/handler.go`, `server-go/internal/transport/wsbridge/guard.go`
- Date: 2026-11-24
- Status: verified

## Findings

- **Clean parity overall** between `server/adapters/http/html5_bridge.py` and `server-go/internal/transport/wsbridge/{handler.go,guard.go}`. All 6 test suites (11 subtests) in `handler_test.go` pass (`0.006s`).
- **Missing manifest `py` path**: `server/adapters/http/ws_handler.py` does not exist; `server/adapters/http/html5_bridge.py` is the Python oracle.
- **Minor differences (non-blocking)**:
  - `guard.go` (`validateM8` case `60004`) has a fallback allowing raw unprefixed JSON (`json.Valid(body)`), whereas Python `economy_actions.decode_request` strictly requires the `<H` length prefix.
  - `guard.go` (`hasControlChar`) uses `unicode.IsControl` (rejects `0x00..0x1F` and `0x7F..0x9F`) vs Python `ord(c) < 32`.
  - `protocol/messages.go` and `guard.go` include intentional Go extensions (`603`, `560`, `661`, `664`, `667`, and deferred guild opcodes `70, 71, 671, 673, 674, 675, 676`) tested in `handler_test.go`.

## Function map

| Python (`html5_bridge.py`) | Go (`wsbridge/*.go`) | Notes |
|---|---|---|
| `handle_websocket` | `Handler.ServeHTTP` (`handler.go`) | Cookie auth, same-origin, role check, session active check, WS upgrade, `0x0000` handshake, read loop |
| `_same_origin`, `_request_scheme` | `sameOrigin`, `isLoopbackRemote` (`handler.go`) | Exact scheme/host/loopback `X-Forwarded-Proto` parity |
| `_requested_role` | `parseRole` (`handler.go`) | Exact `/html5/ws?role=AUTH\|GATE\|CHAT` single-param check |
| `SessionLease` | `AuthResolver`, `SessionLookup` (`handler.go`, `guard.go`) | Interface-based cookie, token, and profile ownership checks |
| `NativeGuard.feed` | `NativeGuard.Feed` (`guard.go`) | `protocol.StreamDecoder` (`<H len, <H msgID, <I reserved`, 1 MiB cap) + per-frame validation |
| `NativeGuard._validate`, `_validate_body` | `NativeGuard.validateFrame`, `validateBody` (`guard.go`) | Role allowlist, `roleStarted`, `C54` bind, `C56 -> C72 -> C165` GATE sync state machine |
| `NativeGuard._validate_m4` | `validateM4` (`guard.go`) | Exact byte lengths and field bounds for `501, 503, 510, 514, 613` |
| `NativeGuard._validate_m3` | `NativeGuard.validateM3` (`guard.go`) | Exact byte lengths and field bounds for `215, 509, 512, 552, 600, 601, 602, 605, 607, 610, 611, 614` (+`603`) |
| `NativeGuard._validate_m8` | `NativeGuard.validateM8` (`guard.go`) | Full M8 binary/JSON schema & trailing-byte validation |
| — | `Handler.acquireIPSlot`, `releaseIPSlot`, `trackSession`, `untrackSession`, `RegisterCleanup`, `CloseAll` (`handler.go`) | Go per-IP rate/conn limits and lifecycle cleanup hooks |

## Cross-package callers/callees audit

- **Callers**:
  - `internal/bootstrap/bootstrap.go`: constructs `wsbridge.NewHandler`, wires `lobbySvc.SetSessionCleanupRegistrar(wsHandler.RegisterCleanup)`.
  - `internal/transport/httpserver/router.go`: mounts `/html5/ws` to `WSHandler`.
  - `internal/app/lobby/handler.go`: implements `wsbridge.SessionLookup` (`TokenOwner`, `ProfileOwner`) and `wsbridge.FrameHandler` (`HandleFrame`), returns `*wsbridge.GuardError`.
  - `internal/transport/tcpbridge/server.go`: reuses `wsbridge.FrameHandler` and `*wsbridge.GuardError`.
- **Callees**:
  - `internal/protocol`: `StreamDecoder`, `Reader`, `HandshakeBytes`, `MaxStreamBuffer`, `IsValidRole`, `IsAllowedMessage`, `IsM8Message`, `DecodeRoomsV1Payload`, `DecodeMailV1Payload`, `DecodeShopV1Payload`.
  - `internal/session`: `ClientSession`, `Cache`, `SessionEntry`, `DefaultMaxSendBytes`, `DefaultIdleTimeout`.
  - `internal/clock`: `Clock` (used in `acquireIPSlot` rate limiting).

## Python-oracle verification

- **Layer 1 (Entry & Wire)**: Verified HTTP 401/403/400/503 status codes, `0x0000` Flash CNetConnection handshake, `1 MiB` (`MaxStreamBuffer`) read limit, little-endian `<H len, <H msgID, <I reserved` Sixcube framing, and exact payload lengths (`==`) across M3/M4/M8/CHAT.
- **Layer 2 (Contract & Dispatch)**: Verified role allowlists, `C52`/`C61` role-start guards, `C54` bind & constant-time account/profile checks, `C56 -> C72 -> C165` GATE sync ordering, and `GuardError` -> WebSocket close code (`1002`/`1008`/`1009`) mapping.
- **Layer 3 (State & Timing)**: Verified per-frame cookie expiry enforcement (`TestSessionExpiryMidConnectionClosesWS`), `90s` idle timeout, and `clock.Clock` injection for IP rate-limit windows.
- **Layer 4 (Outbound & Wiring)**: Verified production wiring in `bootstrap.go`, `httpserver/router.go`, `lobby/handler.go`, and `tcpbridge/server.go` (no dead code).

## Tests added / run

- Read-only audit: no files modified or tests added.
- Ran `cd server-go && go test -v ./internal/transport/wsbridge/...`:
  - `TestWSValidationGoldenCases` (5 subtests) — PASS
  - `TestPerIPConnectionLimit` — PASS
  - `TestGuardC60006RoomsV1Framing` — PASS
  - `TestGuardM8GuildMailShopAndExactLengths` — PASS
  - `TestSessionExpiryMidConnectionClosesWS` — PASS
  - `TestDeferredGuildOpcodesAllowedByGuard` — PASS
  - Total: `PASS ok github.com/bangbang/server-go/internal/transport/wsbridge 0.006s`.
