---
status: accepted
---
# Ngoại lệ bảo mật so với port trung thành

Port trung thành (ADR-0005) có các ngoại lệ có chủ đích vì public server: tách đăng ký khỏi đăng nhập (Python tự tạo tài khoản khi login), hash argon2id thay `sha256(salt+pw)`, bỏ tài khoản test `'1'`, rate limit theo IP/tài khoản cho login/register/TCP connect, giới hạn số kết nối mỗi IP, dùng in-memory session cache + push-invalidate khi logout/reset mật khẩu (bỏ poll DB 5s/socket), giới hạn `/api/bots/*` chỉ cho phòng tập/custom (không ảnh hưởng Ranked/PvP công khai), admin (`/admin/buff/`) chỉ qua loopback/SSH tunnel kèm key file, proxy asset `netzone.id.vn` tắt mặc định. Captcha/email verify để sau. (Ghi chú: phạm vi Flash-first tuân theo ADR-0009, không phát triển thêm UI `www/html5/` hay WebSocket).
