# 03: Xóa trần 480 CCU & Bão broadcast $O(N^2)$ ở `rooms.Hub` và `session.Cache`

Status: resolved
Blocked by: none
Spec: ../spec.md

## Mục tiêu

Triệt tiêu bottleneck #1 khiến server hiện tại vỡ ở ~480 CCU: loại bỏ bão `presence_changed` + `S60007` ($O(N^2 \log N)$ CPU và tràn giới hạn `60000` bytes JSON), chuyển `flushRoomEvents` sang cơ chế $O(k)$ theo tập `dirtyPeers`, dọn rác `h.peers` offline, và tách việc dọn `session.Cache` sang background ticker.

## Phạm vi chi tiết

1. **Opt-in `S60007` (`RoomsV1Reply`) chỉ cho session dùng `C60006` (`internal/app/lobby/`)**:
   - Thêm `roomsV1Subs map[*session.ClientSession]bool` (bảo vệ bởi `s.connMu`, xóa trong `clearConnToken`) vào `lobby.Service`.
   - Đánh dấu `roomsV1Subs[cs] = true` **chỉ khi** session nhận được `MsgCRoomsV1Request` (`C60006`).
   - Trong `flushRoomEventsWithOpts` (`rooms_bridge.go`): chỉ gọi `s.roomHub.Snapshot()` và gửi `S60007` nếu `s.isRoomsV1Subscribed(p.cs)` là `true`. Mọi Flash TCP session không gọi `C60006` sẽ không bao giờ bị ép encode/gửi gói JSON `S60007`.
   - Khi `EncodeRoomsV1Reply` lỗi vượt kích thước (nếu có), ở nhánh `C60006` không trả raw error ra `HandleFrame` (tránh `wsbridge` đá văng WebSocket) mà trả `MsgSTip` hoặc `RoomsV1Reply` lỗi hợp lệ; đồng thời ở `flushRoomEventsWithOpts` chỉ log warn.
2. **Giới hạn kích thước `Online` trong `RoomsV1Reply` (`internal/app/rooms/hub.go`)**:
   - Trong `Hub.snapshotLocked`: giới hạn danh sách `Online` tối đa **100** phần tử (`maxSnapshotOnlinePeers = 100`), ưu tiên các peer đang ở trạng thái `"lobby"` (có thể mời vào phòng) trước, sau đó sắp xếp deterministic theo `ProfileID`. Nhờ vậy kích thước JSON `S60007` luôn nằm gọn dưới ~15KB ở mọi mức CCU.
   - Bổ sung field tổng số người online hoặc giữ đúng contract `RoomsV1Reply` hiện tại không phá vỡ integration test.
3. **Loại bỏ bão `broadcastPresenceLocked` & chuyển `flushRoomEvents` sang $O(k)$ (`hub.go`, `rooms_bridge.go`)**:
   - Gỡ bỏ việc gọi `h.broadcastPresenceLocked()` mỗi khi có người đăng nhập, thoát, đổi trạng thái, hay mỗi lần bất kỳ phòng nào `changedLocked` / `leaveLocked`.
     - Với `wsbridge` / integration tests đang kiểm tra cập nhật presence qua `S60007`, chỉ emit `presence_changed` khi có thay đổi lớn hoặc cho phép client/test dùng `action: "online"` / `"status"`, hoặc chỉ giữ push `presence_changed` cho tập peer có trong `roomsV1Subs` nếu cần (lưu ý kiểm tra kỹ các test trong `rooms_integration_test.go` và `reconnect_integration_test.go` để không làm gãy contract test hiện có!).
   - Thêm `dirtyPeers map[int64]struct{}` vào `rooms.Hub`:
     - Trong `emitLocked(profileID, ev)`: đánh dấu `h.dirtyPeers[profileID] = struct{}{}`.
     - Thêm phương thức `DrainDirtyEvents(maxPerPeer int) []PeerEventBatch` (lấy và xóa danh sách `dirtyPeers`, sort theo `profileID` để deterministic, drain event của đúng những peer có event).
   - Cập nhật `flushRoomEventsWithOpts` dùng `s.roomHub.DrainDirtyEvents(rooms.MaxPeerEvents)` thay vì gọi `s.allPeerSessions()` (vốn copy & sort toàn bộ 2.000 session và khóa `Hub.mu` 2.000 lần mỗi 250ms!).
4. **Garbage Collection `h.peers` đã ngắt kết nối (`internal/app/rooms/hub.go`)**:
   - Trong `Unregister` và `Sweep`: nếu một `peer` có `!peer.connected`, không còn trong `h.membership`, `h.queue`, `h.reserved`, `h.pvpQueueByPeer`, `h.pvpReserved` và không có invite chưa hết hạn liên quan (cả `fromID` lẫn `toID`), thực hiện `delete(h.peers, pid)` để kích thước map `h.peers` luôn tỷ lệ thuận với CCU hiện tại thay vì phình vô hạn theo tổng số lượt đăng nhập từ lúc boot server.
5. **Tách dọn `session.Cache` khỏi `MintGameToken` (`internal/session/cache.go`, `internal/bootstrap/bootstrap.go`)**:
   - Bỏ lời gọi `c.pruneExpiredLocked(now)` ra khỏi `MintGameToken` (chỉ kiểm tra va chạm token ngẫu nhiên trong O(1)).
   - Trong `bootstrap.Run`: thêm ticker nền mỗi `30s` gọi `cache.PruneExpired(clk.Now())` (tạo 1 helper hoặc giữ tham chiếu `cache` trong `bootstrap.Run`).

## Các file dự kiến chạm tới

- `server-go/internal/app/rooms/hub.go` (và `hub_test.go`)
- `server-go/internal/app/lobby/handler.go`
- `server-go/internal/app/lobby/rooms_bridge.go`
- `server-go/internal/app/lobby/rooms_integration_test.go` (kiểm tra tính tương thích)
- `server-go/internal/session/cache.go` (và `cache_test.go` nếu có)
- `server-go/internal/bootstrap/bootstrap.go`

## Tiêu chí nghiệm thu

- Toàn bộ integration tests hiện tại (`rooms_integration_test.go`, `reconnect_integration_test.go`, `hub_test.go`) pass 100% dưới `-race`.
- Unit test mới xác nhận:
  - Với 2.000 peer đăng ký trên `Hub`, thao tác tạo/ready/rời phòng chỉ đưa tối đa thành viên phòng đó vào `dirtyPeers` (`DrainDirtyEvents` không chạm vào ~1.990 peer còn lại).
  - `Snapshot` với 2.000 peer online luôn trả mảng `Online` <= 100 phần tử và encode `S60007` < `RoomsV1MaxReplyBytes` (60.000 bytes).
  - Session Flash TCP không gửi `C60006` sẽ không bao giờ nhận frame `MsgSRoomsV1Reply (60007)`.
  - Sau khi 2.000 peer `Unregister` (không còn trong trận/hàng đợi), `len(h.peers)` trở về `0`.
  - `MintGameToken` không còn quét full maps `byCookie`/`byToken`/`gameTokens`.

## Comments

- Đã thêm `roomsV1Subs` opt-in cho `S60007` (chỉ bật khi gửi `C60006`, xử lý lỗi encode `S60007` an toàn không ngắt socket).
- Đã giới hạn `Snapshot().Online` tối đa 100 peer (ưu tiên `"lobby"`), gỡ bỏ `broadcastPresenceLocked()`, thêm `dirtyPeers` + `DrainDirtyEvents` $O(k)$ trong `rooms.Hub` + `flushRoomEventsWithOpts`, thêm GC `h.peers` offline an toàn với reconnect grace, và tách `PruneExpired` sang background ticker 30s trong `bootstrap.Run`.
- Đã chạy `go test -race ./internal/session/... ./internal/app/rooms/... ./internal/app/lobby/...` (gồm `TestHub2000PeersDirtyEventsCapAndGC` và `TestFlashTCPSessionDoesNotReceiveS60007`) pass 100%.
