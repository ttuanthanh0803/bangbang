# 10: M1 — WebSocket session transport

Status: done
Blocked by: 06, 09
Spec: ../spec.md

## Mục tiêu
Kết nối WS `/html5/ws?role=AUTH|GATE|CHAT` nối thẳng vào session Go (ADR-0003).

## Phạm vi
- Port các lớp kiểm của `html5_bridge.py`: Origin, SessionLease (cookie↔token↔profile đọc từ **in-memory session cache**, nhận tín hiệu push-disconnect khi logout/admin reset mật khẩu — bỏ poll Postgres mỗi 5s), `ALLOWED_MESSAGES`, validator payload M3/M4/M8.
- `ClientSession`: 1 read goroutine + 1 write goroutine, `sendCh` giới hạn theo byte (4MB), client nghẽn bị ngắt sạch.
- Giới hạn số kết nối/IP và rate limit WS connect.
- Sixcube framing/reader/writer trong `internal/protocol`.

## Tiêu chí nghiệm thu
- Golden từ ticket 03 (ca bị chặn và ca hợp lệ) pass.
- Test client chậm không làm block nơi gửi; test không rò goroutine khi đóng kết nối.
- `go test -race ./internal/protocol/... ./internal/transport/... ./internal/session/...` pass.

## Comments
- Cần cài Go 1.24+ (và Docker nếu ticket dùng Postgres) trước khi giao cho agent; hiện chưa có `go` trong môi trường.
- 2026-11-22 (Done): Đã triển khai WS session transport & Sixcube wire protocol trong Go:
  - `server-go/internal/protocol/{messages.go,frame.go,codec.go,packets.go}`: framing `<H len <H msgID <I 0`, `StreamDecoder` (1 MiB buffer cap), `sync.Pool` batch encoder, `HandshakeBytes` (`0x00 0x00`), little-endian `Reader`/`Writer`, `GarageTank` (22 trường), `InventoryItem` (12 trường), S901/S902/S903/S906/S1003/S1008/S1501/S1724/S3500.
  - `server-go/internal/session/{client_session.go,registry.go}`: 1 read + 1 write goroutine/socket, hàng đợi giới hạn byte 4 MiB không block người gửi, tự ngắt client chậm, push-disconnect qua `session.Cache`, `OnlineRegistry` chặn trùng bind GATE.
  - `server-go/internal/transport/wsbridge/{guard.go,handler.go}`: `github.com/coder/websocket`, kiểm tra Same-Origin (403), auth cookie qua cache (401), role query `AUTH|GATE|CHAT` (400), cap kết nối & rate limit theo IP (429), port đầy đủ `NativeGuard` (`ALLOWED_MESSAGES`, M3/M4/M8 validators).
  - Verified: `go test -race -v ./internal/protocol/... ./internal/session/... ./internal/transport/wsbridge/...` (bao gồm 5 golden cases `ws_validation.json`, test client chậm, test không rò goroutine) pass hoàn toàn.
