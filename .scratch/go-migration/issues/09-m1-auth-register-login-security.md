# 09: M1 — Auth: đăng ký/đăng nhập an toàn

Status: ready-for-human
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
