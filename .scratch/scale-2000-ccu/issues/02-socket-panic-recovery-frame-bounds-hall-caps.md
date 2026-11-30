# 02: Panic Recovery cho Socket Goroutines, Safe Frame > 64KB & Giới hạn Sảnh Flash (`S1724`, `hallWatchers`)

Status: resolved
Blocked by: none
Spec: ../spec.md

## Mục tiêu

Loại bỏ nguy cơ sập toàn bộ process server khi một frame Sixcube vô tình vượt quá giới hạn 64KB (`65535` bytes) hoặc có panic cục bộ trên 1 kết nối, đồng thời ngăn bão gói tin và đơ UI ở Sảnh Flash (`S1724` và `AddPlayerList`/`DelPlayerList`) khi đạt 2.000 CCU.

## Phạm vi chi tiết

1. **Panic recovery trên toàn bộ socket goroutines (`session`, `tcpbridge`)**:
   - Trong `server-go/internal/session/client_session.go`: bọc `defer recover()` trong `readLoop` và `writeLoop`, ghi log `slog.Error` kèm `debug.Stack()` và đóng session sạch sẽ (tuyệt đối không để panic thoát ra ngoài làm sập cả server).
   - Trong `server-go/internal/transport/tcpbridge/server.go`: bọc `defer recover()` trong `handleConn` và `handlePolicyConn`, ghi log stack trace và đóng `rawConn`.
2. **Mã hóa frame an toàn không panic (`protocol`, `lobby`)**:
   - Trong `server-go/internal/protocol/frame.go`: thêm `EncodeFrameSafe(msgID uint16, payload []byte) ([]byte, error)` trả về `ErrFrameTooLarge` khi `HeaderSize + len(payload) > MaxFrameSize` (thay vì `panic`), hoặc dùng helper an toàn ở mọi điểm encode danh sách động (`EncodeHallDisplayList`, `EncodeGaragePayload`, `EncodeInventoryList`).
   - Kiểm tra các chỗ gọi `EncodeFrame` với dữ liệu biến thiên độ dài theo số lượng phần tử (`handleHallDisplay`, `EncodeInventoryList`, `EncodeGaragePayload`) để đảm bảo lỗi vượt kích thước được xử lý trả lỗi/log cảnh báo gọn gàng thay vì làm crash goroutine.
3. **Giới hạn kích thước danh sách phòng `S1724` (`handleHallDisplay` trong `internal/app/lobby/rooms_bridge.go`)**:
   - Trong `handleHallDisplay`: khi danh sách phòng chờ từ `s.roomHub.ListRooms()` (sau khi lọc `reqType`) có nhiều phần tử:
     - Sắp xếp ưu tiên: phòng còn chỗ trống (`HumanCount < MaxPlayers`) và không khóa mật khẩu lên đầu, giữ ổn định thứ tự phụ theo `RoomID`.
     - Cắt tối đa **300 phòng** (`maxHallDisplayRooms = 300`), và tiếp tục kiểm tra tổng byte không vượt quá giới hạn an toàn dưới `MaxFrameSize` (ví dụ `60000` bytes) trước khi gọi `EncodeHallDisplayList`.
4. **Tự động tắt `hallWatchers` khi người chơi rời sảnh (`internal/app/lobby/`)**:
   - Hiện tại `s.hallWatchers[profileID]` chỉ được tắt khi client gửi `MsgCOutHall` hoặc disconnect, nên nếu client mở sảnh rồi vào phòng/matchmaking/trận mà không gửi `MsgCOutHall` thì vẫn tiếp tục nhận broadcast `EncodeAddPlayerList` / `EncodeDelPlayerList`.
   - Gọi `s.setHallWatcher(profileID, false)` tại các điểm chuyển trạng thái: tạo/vào phòng (`MsgCRoomCreate`, `MsgCRoomJoin`, `MsgCRoomsV1Request` `create`/`join`/`accept`), tham gia hàng đợi (`MsgCHallListLegacy`, `rank_queue`), hoặc vào Solo PvE / World Boss (`enterSoloPvE`, World Boss start).

## Các file dự kiến chạm tới

- `server-go/internal/session/client_session.go` (và `client_session_test.go`)
- `server-go/internal/transport/tcpbridge/server.go`
- `server-go/internal/protocol/frame.go` (và `protocol_test.go`)
- `server-go/internal/app/lobby/rooms_bridge.go`
- `server-go/internal/app/lobby/handler.go`

## Tiêu chí nghiệm thu

- Test chứng minh:
  - Nếu handler trong `ClientSession.StartRead` hoặc `tcpbridge.handleConn` bị panic, chỉ duy nhất kết nối đó bị đóng và log stack trace, các kết nối khác và server tiếp tục chạy bình thường.
  - `EncodeFrameSafe` trả `protocol.ErrFrameTooLarge` (không panic) khi payload > `65535 - 8` bytes.
  - Tạo 1.500 phòng chờ trong `roomHub` và gọi `handleHallDisplay`: gói `S1724` trả về luôn `<= 65535` bytes, chứa tối đa 300 phòng, ưu tiên phòng chưa đầy.
  - Sau khi client gửi `MsgCPlayerList` (`type=1`) rồi tạo/vào phòng hoặc vào trận, client đó không còn nằm trong `hallWatchers` và không nhận `AddPlayerList`/`DelPlayerList`.
- Chạy `cd server-go && go test -race ./internal/session/... ./internal/protocol/... ./internal/transport/tcpbridge/... ./internal/app/lobby/...` pass 100%.

## Comments

- Đã bọc `defer recover()` + đóng socket sạch ở `ClientSession.readLoop`/`writeLoop` và `tcpbridge.handleConn`/`handlePolicyConn`.
- Đã thêm `protocol.EncodeFrameSafe`, `protocol.EncodeHallDisplayListSafe`, giới hạn `EncodeQuestV1Frame` và `encodeGarageFrame`.
- Đã giới hạn `handleHallDisplay` (`S1724`) tối đa 300 phòng ưu tiên còn chỗ/không mật khẩu + trần ~60KB, và tự động tắt `hallWatchers` khi vào phòng/hàng đợi/Solo PvE/World Boss/khán giả.
- Đã chạy `go test -race ./internal/session/... ./internal/protocol/... ./internal/transport/tcpbridge/...` và `go test -race ./internal/app/lobby -run 'TestHandleHallDisplay|TestHallWatchers'` pass 100%.
