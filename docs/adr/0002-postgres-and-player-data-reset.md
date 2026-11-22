---
status: accepted
---
# PostgreSQL ngay từ đầu, chuẩn hóa schema, reset dữ liệu người chơi

Server Go dùng PostgreSQL (pgx/v5 + sqlc + goose), schema chuẩn hóa: `worlds.state` (JSON tự do ~33 key, ghi đè cả blob mỗi lần lưu) được tách thành bảng quan hệ, tiền tệ là BIGINT cập nhật nguyên tử kèm bảng `ledger`. SQLite chỉ còn phục vụ server Python. Dữ liệu người chơi hiện tại (6 users) bị reset hoàn toàn khi lên Go, không viết tool migrate. Tài khoản đăng ký mới trên Postgres khởi tạo từ gói tân thủ public (`data/gamedata/starter_profile.json`: level 1, 1–3 tank cơ bản, vàng khởi đầu ít); các tài khoản test / `/admin/buff/` tự cấp đủ 91 tank khi kiểm thử.

## Considered Options
- **SQLite 1 writer (modernc.org/sqlite):** đủ cho 1 máy nhưng không scale ngang và ghi đè blob gây race giữa shop/mail. Loại vì mục tiêu public.
- **Postgres + giữ `worlds.state` thành JSONB:** an toàn hơn nhưng không giải quyết write amplification. Loại.
- **ORM (GORM):** loại; cần kiểm soát SQL cho giao dịch kinh tế.
- **Lớp `Repository` trừu tượng nhiều sub-store "để đổi DB":** loại (YAGNI), sqlc đã type-safe.

## Consequences
Oracle Python không so được DB, chỉ so combat và golden gói tin. Test cần Postgres thật (docker/testcontainers). Bảng static `client_*` không nằm trong Postgres (xem ADR-0006).
