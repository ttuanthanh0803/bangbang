# 10: M1 — WebSocket session transport

Status: ready-for-human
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
