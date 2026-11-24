---
status: accepted
---
# Tập trung Flash client (Sixcube TCP + Policy + HTTP CAPI), ngừng dùng HTML5 client

Dự án chuyển hướng từ HTML5 WebSocket sang tập trung hoàn toàn vào **Flash client** gốc. Cả server Python (`server/`) và server Go (`server-go/`) phục vụ Sixcube binary TCP (`:49119`), Flash Socket Policy (`:41843`), và HTTP CAPI (`/*.php` + static Flash assets + `/admin/buff/` trên `:19083`). Ngừng sử dụng và không phát triển thêm trên HTML5 client (`www/html5/`, `html5_bridge.py`, `wsbridge`).

Quyết định này thay thế **ADR-0003** (`0003-html5-only-transport.md`).

## Considered Options
- **Tiếp tục duy trì song song cả HTML5 và Flash:** phải nhân đôi ma trận kiểm thử UI/protocol (JSON WebSocket + Sixcube TCP), lệch ưu tiên phát triển tính năng Flash mới. Loại.

## Consequences
- Quá trình parity review, test giao thức nhị phân, và các tính năng mới ưu tiên giao thức Flash gốc (`tcpbridge`, `protocol/`, `arena/packets.go`) và HTTP CAPI (`/*.php`).
- Mã nguồn `wsbridge`, `html5_bridge.py`, và `www/html5/` hiện có được giữ nguyên ở trạng thái legacy/đóng băng để tham chiếu nhưng không phát triển thêm và không làm blocker cho các mốc Flash hoặc nghiệm thu parity.
- Các nguyên tắc bảo mật public server trong **ADR-0008** vẫn giữ nguyên hiệu lực (argon2id, rate limit, giới hạn kết nối theo IP, `/admin/buff/` chỉ qua loopback, tắt proxy `netzone.id.vn` mặc định), áp dụng cho HTTP CAPI / auth / Sixcube TCP thay cho UI `www/html5/` hay WebSocket.
