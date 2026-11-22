# 09: M1 — Auth: đăng ký/đăng nhập an toàn

Status: done
Blocked by: 08
Spec: ../spec.md

## Mục tiêu
Auth cho public server (ADR-0008).

## Phạm vi
- Endpoint `POST /api/register` riêng, `POST /api/login` không tự tạo tài khoản; hash argon2id; bỏ tài khoản test `'1'`.
- Cập nhật tối thiểu UI login trong `www/html5/` (thêm tab/form Đăng ký gọi `POST /api/register`), giữ nguyên toàn bộ phần game client còn lại.
- In-memory session cache (kèm đồng bộ ghi Postgres khi login/logout/revoke) và push-invalidate các socket đang mở khi logout hoặc admin reset mật khẩu (không poll Postgres 5s/socket).
- Rate limit theo IP/tài khoản cho login/register; session cookie (HttpOnly, SameSite, Secure khi TLS).
- Phản hồi tương thích định dạng client ở các chỗ không đổi theo ADR (so golden từ ticket 03).

## Tiêu chí nghiệm thu
- Test: đăng ký trùng tên, login sai quá ngưỡng bị chặn, login tài khoản không tồn tại không tạo mới, mật khẩu không lưu dạng rõ, logout/reset mật khẩu đẩy ngắt session cache ngay lập tức.
- Thủ công: mở `/html5/` đăng ký tài khoản mới và đăng nhập thành công qua UI mới.
- `go test -race` pass.

## Comments
- Cần cài Go 1.24+ (và Docker nếu ticket dùng Postgres) trước khi giao cho agent; hiện chưa có `go` trong môi trường.
- 2026-11-22 (Done): Đã triển khai Auth an toàn (ADR-0008):
  - `server-go/internal/app/auth/{password.go,ratelimit.go,service.go}`: Argon2id (`$argon2id$v=19$m=65536,t=2,p=1$...`, constant-time verify), tách `Register` và `Login` (không tự tạo user khi login, bỏ tài khoản `'1'`), sliding-window rate limit theo IP & tài khoản (`429`), `RefreshSession` cấp `loginToken` 5 phút mà giữ nguyên cookie 24h, `Logout` & `ResetPassword` xóa DB + push-invalidate qua `session.Cache`.
  - `server-go/internal/session/cache.go`: In-memory session/game-token cache + subscriber push-invalidation (`RevokeCookie`, `RevokeUser`).
  - `server-go/internal/transport/httpserver/auth.go`: HTTP endpoints `POST /api/{register,login,session,logout}` với cookie `HttpOnly`, `SameSite=Lax`, `Secure` (khi TLS/config).
  - UI đăng ký tối thiểu trong `www/html5/{net.js,m8_ui.js,index.html,app.js}`: thêm nút/mode chuyển Đăng ký gọi `POST /api/register`.
  - Verified: `go test -race -v ./internal/app/auth/... ./internal/session/... ./internal/transport/httpserver/...` pass trên Postgres thật.
