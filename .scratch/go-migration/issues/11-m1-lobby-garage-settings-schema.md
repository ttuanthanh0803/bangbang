# 11: M1 — Lobby, garage, settings và schema chuẩn hóa

Status: ready-for-human
Blocked by: 07, 08, 10
Spec: ../spec.md

## Mục tiêu
Đăng nhập HTML5 vào sảnh, thấy nhân vật/garage/túi đồ, giữ ping.

## Phạm vi
- Chuẩn hóa các key liên quan của `worlds.state` (char_*, level, tank_*, halo, skin, avatar, settings...) thành bảng + migration.
- Khởi tạo nhân vật mới cho tài khoản đăng ký lần đầu từ `data/gamedata/starter_profile.json` (level 1, 1–3 tank cơ bản, vàng khởi đầu ít); hỗ trợ test/dev buff cấp 91 tank từ `/admin/buff/`.
- Patch template 1016/1023/1100/1150, AUTH/GATE/CHAT routing, ping 61→1003, và các HTTP routes `/capi*` + `character_info`.
- Danh sách key `worlds.state` chưa thuộc ticket này được ghi vào Comments để gán cho M3–M5.

## Tiêu chí nghiệm thu
- Golden lobby từ ticket 03 pass (trừ các ca ADR-0008).
- Thủ công: đăng ký tài khoản mới trên Go, vào được sảnh HTML5 (`/html5/`), thấy garage và ping ổn định.
- `go test -race` pass.

## Comments
- Cần cài Go 1.24+ (và Docker nếu ticket dùng Postgres) trước khi giao cho agent; hiện chưa có `go` trong môi trường.
