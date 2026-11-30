# 01: TrustedProxies, khóa `/admin` qua Tunnel, PROXY protocol & Per-IP Guard cho TCP

Status: resolved
Blocked by: none
Spec: ../spec.md

## Mục tiêu

Xử lý hoàn chỉnh bài toán nhận diện IP thật và bảo mật ranh giới mạng cho mô hình **Homelab chạy sau Cloudflare Tunnel (HTTP `:19083`) + VPS nhẹ chuyển tiếp WireGuard (Flash TCP `:49119`, Policy `:41843`)**, tránh gom toàn bộ 2.000 người chơi vào chung 1 IP `127.0.0.1` và bịt lỗ hổng truy cập `/admin/*` qua Tunnel.

## Phạm vi chi tiết

1. **Cấu hình mạng & proxy trong `server-go/internal/config/config.go`**:
   - Thêm các field vào `Config`, CLI flags và env vars tương ứng:
     - `TrustedProxies string` (`--trusted-proxies`, `BB_TRUSTED_PROXIES`, mặc định `""`): danh sách CIDR/IP phân cách bởi dấu phẩy (ví dụ `127.0.0.1/32,::1/128,10.66.66.0/24`), parse sẵn thành `[]netip.Prefix` và validate ngay trong `Config.Validate()`.
     - `TCPProxyProtocol bool` (`--tcp-proxy-protocol`, `BB_TCP_PROXY_PROTOCOL`, mặc định `false`): bật đọc PROXY protocol v1/v2 trên `tcpbridge` và `ServePolicy` khi peer nằm trong `TrustedProxies`.
     - `TCPMaxConnsPerIP int` (`--tcp-max-conns-per-ip`, `BB_TCP_MAX_CONNS_PER_IP`, mặc định `30`): giới hạn số kết nối TCP đồng thời trên mỗi IP thật (`<= 0` để tắt).
     - `TCPConnectRatePerMin int` (`--tcp-connect-rate-per-min`, `BB_TCP_CONNECT_RATE_PER_MIN`, mặc định `60`): giới hạn tốc độ mở kết nối TCP mới trên mỗi IP thật (`<= 0` để tắt).
2. **Nhận diện IP thật trên HTTP & WS (`httpserver`, `wsbridge`)**:
   - Tạo helper trích xuất IP thật theo `TrustedProxies`:
     - Nếu `RemoteAddr` **không** thuộc `TrustedProxies`: trả về IP từ `RemoteAddr` (bỏ qua hoàn toàn các header giả mạo từ client).
     - Nếu `RemoteAddr` **thuộc** `TrustedProxies`: kiểm tra theo thứ tự `CF-Connecting-IP` (parse đúng 1 IP hợp lệ) $\rightarrow$ `X-Forwarded-For` (IP hợp lệ đầu tiên ngoài chuỗi trusted proxies hoặc phần tử trái cùng) $\rightarrow$ `X-Real-IP` $\rightarrow$ fallback `RemoteAddr`.
   - Áp dụng cho `RegisterAuthRoutes` (`/api/register`, `/api/login` trong `internal/transport/httpserver/auth.go`), `WrapWithHardening` (`internal/transport/httpserver/hardening.go`), và `wsbridge.Handler` (`internal/transport/wsbridge/handler.go`).
3. **Khóa chặt `/admin/*` & `/api/admin/*` (`internal/transport/httpserver/router.go`)**:
   - Cập nhật `isLoopbackRequest(r)` thành `isDirectLoopbackAdminRequest(r)`:
     - Kiểm tra `r.RemoteAddr` là loopback **VÀ** request **không chứa** bất kỳ proxy header nào (`CF-Connecting-IP`, `Cf-Ray`, `X-Forwarded-For`, `X-Real-IP`, `Forwarded`).
     - Mọi request đi qua `cloudflared` (dù `RemoteAddr == 127.0.0.1`) tới `/admin/buff*`, `/admin/accounts*`, `/admin/mail/*`, `/api/admin/*` đều trả `403 Forbidden`.
   - Với `POST /api/admin/buff-91` trong `router.go`: bắt buộc kiểm tra thêm `X-Admin-Key` (hoặc bearer/header đồng nhất với `SocialAdminHandler`) bằng `subtle.ConstantTimeCompare` với `opts.AdminKey` ngay cả trên loopback.
4. **PROXY protocol & Per-IP Guard trên `tcpbridge` (`internal/transport/tcpbridge/server.go`)**:
   - Khi `TCPProxyProtocol` bật và `rawConn.RemoteAddr()` thuộc `TrustedProxies`: đọc header PROXY protocol v1 (`PROXY TCP4/TCP6 <srcIP> <dstIP> <srcPort> <dstPort>\r\n`) hoặc v2 (12-byte signature `\x0D\x0A\x0D\x0A\x00\x0D\x0A\x51\x55\x49\x54\x0A` + address family/length) với read deadline ngắn (ví dụ `2s`) trước khi peek `<policy-file-request/>` hoặc gửi `HandshakeBytes`. Nếu kết nối từ `TrustedProxies` gửi sai/thiếu header hợp lệ thì đóng ngay; bảo toàn bất kỳ byte dữ liệu thừa nào đã đọc sau header đưa vào `prebuf`/`MultiReader`.
   - Thêm per-IP slot & connect-rate limiter (`acquireIPSlot` / `releaseIPSlot`) áp dụng cho cả `Server.handleConn` (`:49119`) và `ServePolicy` (`:41843`) dựa trên IP thật sau khi parse PROXY protocol.
   - Bổ sung cơ chế dọn các entry hết hạn (> 2 phút không hoạt động) trong `connectHist` cho cả `tcpbridge` và `wsbridge` để tránh rò rỉ bộ nhớ theo thời gian dài.

## Các file dự kiến chạm tới

- `server-go/internal/config/config.go` (và `config_test.go`)
- `server-go/internal/bootstrap/bootstrap.go`
- `server-go/internal/transport/httpserver/auth.go`
- `server-go/internal/transport/httpserver/hardening.go`
- `server-go/internal/transport/httpserver/router.go`
- `server-go/internal/transport/wsbridge/handler.go`
- `server-go/internal/transport/tcpbridge/server.go` (và `server_test.go`)

## Tiêu chí nghiệm thu

- Unit/integration test chứng minh:
  - Khi `TrustedProxies` chứa `127.0.0.1/32`: 50 request `POST /api/login` từ 50 IP khác nhau trong `CF-Connecting-IP` đều không bị rate limit bởi cùng bucket `127.0.0.1`; ngược lại request trực tiếp từ IP không thuộc `TrustedProxies` giả mạo `CF-Connecting-IP` vẫn bị giới hạn theo `RemoteAddr`.
  - Request từ `127.0.0.1` có kèm `CF-Connecting-IP` hoặc `Cf-Ray` hoặc `X-Forwarded-For` tới `/admin/buff`, `/api/admin/buff-91`, `/api/admin/session` đều bị chặn `403 Forbidden`; `POST /api/admin/buff-91` thiếu/sai `X-Admin-Key` bị từ chối.
  - `tcpbridge` nhận header PROXY protocol v1 & v2 từ trusted CIDR, trích đúng client IP thật, thực thi `MaxConnsPerIP` và `ConnectRatePerMin` theo từng client IP thật, và giải phóng slot + dọn `connectHist` sạch sẽ khi ngắt kết nối.
- Chạy `cd server-go && go test -race ./internal/config/... ./internal/transport/...` pass 100%.

## Comments

- Đã triển khai `internal/netutil`, `Config.TrustedProxies`/`TCPProxyProtocol`/`TCPMaxConnsPerIP`/`TCPConnectRatePerMin`, `isDirectLoopbackAdminRequest`, `AdminKey` guard trên `POST /api/admin/buff-91`, `wsbridge` trusted-proxy + `connectHist` GC, và `tcpbridge` PROXY protocol v1/v2 + per-IP guard.
- Đã chạy `go test -race ./internal/config/... ./internal/netutil/... ./internal/transport/tcpbridge/... ./internal/transport/wsbridge/...` và các test `httpserver` (`TestTrustedProxiesLoginRateLimitAndSpoofProtection`, `TestAdminRoutesRejectTunnelProxyHeadersAndRequireAdminKey`, `TestHardening*`, `TestSocialAdmin*`) pass 100%. (Lưu ý: `TestAssetServerEmptyBattleFallbacks` thuộc diff chưa commit trước đó của workspace không liên quan Ticket 01).
