# BangBang — Hướng dẫn cài đặt và chạy (Flash Client)

Dự án tập trung hoàn toàn vào **Flash client gốc** qua **Sixcube TCP**, **Flash Socket Policy** và **HTTP CAPI** (`/*.php` + tài nguyên SWF/DAT trong `www/`). Theo [ADR-0009](./docs/adr/0009-flash-first-transport.md), HTML5 client (`www/html5/`) đã ngừng sử dụng và không phát triển thêm.

---

## 1. Cấu trúc cổng và giao thức (Flash-First)

| Thành phần | Cổng mặc định | Vai trò |
|---|---|---|
| **HTTP CAPI & Assets** | `127.0.0.1:19083` | Phục vụ trang vào game (`/` / `index.html`), `crossdomain.xml`, SWF/DAT/XML trong `www/` và các endpoint `/*.php` |
| **Sixcube TCP** | `127.0.0.1:49119` | Kết nối nhị phân thời gian thực cho sảnh, phòng, kho đồ và trận đấu Flash |
| **Flash Socket Policy** | `127.0.0.1:41843` | Phục vụ `<policy-file-request/>` cho Flash Player khi kết nối socket |
| **Web Buff (Admin cục bộ)** | `http://127.0.0.1:19083/admin/buff/` | Trang quản trị loopback để tạo tài khoản, gửi vật phẩm/tiền và bật/tắt log chẩn đoán |

---

## 2. Khởi động server

### Chạy bằng Python Oracle (`server/`)

```bash
./choi_ngay.sh
```

- Tự dùng `.venv/bin/python` (hoặc `python3`) để khởi chạy `python -m server.launcher`.
- Dữ liệu người chơi lưu trong `data/bangbang.sqlite3`.

### Chạy bằng Go Server (`server-go/`)

Yêu cầu PostgreSQL đang chạy (mặc định `postgres://postgres:postgres@127.0.0.1:5432/bangbang?sslmode=disable`, có thể ghi đè qua biến môi trường `BB_DATABASE_URL`):

```bash
./choi_ngay_go.sh
```

- Tự build `server-go/bangbang-server` (nếu chưa có binary) và chạy với cấu hình mặc định HTTP `:19083`, TCP `:49119`, Policy `:41843`.

---

## 3. Mở Flash client & đăng nhập

1. Đợi server khởi động hoàn tất và mở đủ 3 cổng (`19083`, `49119`, `41843`).
2. Mở Flash Player / trình duyệt hỗ trợ Flash hoặc launcher trỏ tới `http://127.0.0.1:19083/` (hoặc tải `TankLoader.swf` / `TankLoaderR150.swf`).
3. Đăng nhập bằng tài khoản sẵn có hoặc tạo tài khoản mới qua Web Buff (xem mục 5).

> **Lưu ý:** Không sử dụng giao diện `/html5/` hay WebSocket `/html5/ws`; mọi tính năng và bản sửa lỗi mới chỉ triển khai cho Flash client.

---

## 4. Điều khiển cơ bản trong trận

| Thao tác | Điều khiển mặc định |
|---|---|
| Di chuyển | `W`, `A`, `S`, `D` hoặc các phím mũi tên |
| Ngắm | Di chuyển chuột trong vùng trận |
| Bắn thường | Chuột trái |
| Kỹ năng | Xem phím ngay trên ô kỹ năng (thường là `E`, `Space`, `R`, `Q` tùy tank) |

---

## 5. Dùng Web Buff (`/admin/buff/`)

Web buff chỉ mở trên loopback (`127.0.0.1`) để quản lý tài khoản và tiếp tế đồ:

1. Mở file `data/admin_buff.key` (tự sinh ở lần chạy đầu) và sao chép nội dung khóa.
2. Truy cập `http://127.0.0.1:19083/admin/buff/`, dán khóa vào ô **Khóa quản trị riêng** và bấm **Mở khóa**.
3. Dùng **Quản lý tài khoản** để tạo tài khoản mới; đăng nhập vào game ít nhất 1 lần để tạo nhân vật rồi quay lại Web Buff gửi vật phẩm/tiền qua **Hòm thư**.

---

## 6. Bật/tắt ghi log chẩn đoán

- Mặc định tắt log gói tin khi khởi động.
- Trong Web Buff đã mở khóa, bấm **Bật ghi log** trước khi tái hiện lỗi và **Tắt ghi log** sau khi xong.
- Log được ghi tại `data/packet_log/` (`diagnostic.log` và tối đa 2 file xoay vòng).

---

## 7. Dữ liệu & sao lưu

- **Python Oracle:** lưu tại `data/bangbang.sqlite3` (không tự ý xóa các file `-wal` / `-shm` khi server đang chạy; dừng server bằng `Ctrl+C` trước khi sao lưu thư mục `data/`).
- **Go Server:** lưu trong PostgreSQL theo schema chuẩn hóa (`ADR-0002`); gamedata đọc bất biến từ `data/xmlpack/*.xml` và `data/gamedata/` (`ADR-0006`).
- **Tài liệu kỹ thuật cho dev/agent:** xem [GLOSSARY.md](./GLOSSARY.md), [docs/agents/domain.md](./docs/agents/domain.md), [docs/agents/parity-review.md](./docs/agents/parity-review.md), và [docs/adr/0009-flash-first-transport.md](./docs/adr/0009-flash-first-transport.md).

---

## 8. Lỗi thường gặp với Flash Client

| Hiện tượng | Cách xử lý |
|---|---|
| Flash kẹt ở màn hình tải / không kết nối socket | Kiểm tra cả 3 cổng `19083` (HTTP), `49119` (Sixcube TCP) và `41843` (Flash Policy) đang lắng nghe và không bị firewall chặn. |
| Lỗi tải `TankLib.dat` / `mdlist.xml` / `rez/` | Kiểm tra thư mục `www/` còn nguyên vẹn; xóa cache Flash/trình duyệt và tải lại từ `http://127.0.0.1:19083/`. |
| Lỗi `crossdomain` hoặc socket policy timeout | Kiểm tra `www/crossdomain.xml` và server Policy `:41843` đang phản hồi `<policy-file-request/>`. |
| Web buff báo khóa không đúng | Dùng đúng nội dung `data/admin_buff.key` trong cùng thư mục `data/` của server đang chạy. |
| Không tìm thấy nhân vật trong Web Buff | Đăng nhập tài khoản mới vào Flash client ít nhất 1 lần để khởi tạo nhân vật rồi tải lại Web Buff. |
