# 11: M1 — Lobby, garage, settings và schema chuẩn hóa

Status: done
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
- 2026-11-22 (Done): Đã hoàn thành Lobby, Garage, Settings & Schema chuẩn hóa (ADR-0002, ADR-0003, ADR-0006, ADR-0008):
  - `server-go/migrations/00002_lobby_profiles_garage.sql` + `internal/store/postgres/queries/lobby.sql`: chuẩn hóa bảng `profiles` (sequence bắt đầu `30000800`), `garage_tanks` (22 trường `GARAGE_FIELDS`), `inventory_items` (12 trường `inventory.FIELDS`), `profile_settings` (khóa `79`/`88`).
  - `server-go/internal/app/lobby/{starter.go,templates.go,handler.go}`: khởi tạo nhân vật mới từ `data/gamedata/starter_profile.json` (Lv1, 3 tank cơ bản, 1000 gold, 5000 silver, Ash avatar + ledger audit) trong transaction; endpoint dev/test `/api/admin/buff-91` khóa loopback cấp 91 tank khi bật `--enable-admin-buff`; patch frame `1005`/`1016`/`1023`/`1036`/`1047`/`1100` (kèm container 7)/`1150` (cờ `ext_flag & 2` cho tank chủ chiến), bỏ `1003`/`1303`; routing AUTH (`C52`/`C51` → `S903`/`S901`/`S906`), GATE (`C52`/`C54`/`C56`/`C72`/`C165`/`C61`/`C79`/`C88`/`C607`), CHAT (`C54`/`C60` → `S3500`).
  - `server-go/internal/transport/httpserver/{capi.go,router.go}` & `internal/bootstrap/bootstrap.go`: `/health`, `/api/*`, `/html5/ws`, `/capi*`, `/goodsshopquery.php`, `observechar.php` & rank routes, static `www/` (chống path traversal, không mirror ra ngoài).
  - Danh sách key của `worlds.state` chưa thuộc M1, được gán lại cho các milestone sau:
    - **M3 (Phòng, matchmaking, battle session):** `room`, `battle`, `bot`, `bots`, `ally_bot`, `bot_cosmetics_prepared`, `game_token` (token phiên game in-memory trong `session.Cache`).
    - **M4–M5 (Meta, progression, ranked):** `elo`, `elo_section`, `pre_elo_section`, `season_id`, `rank_bot_roster`, `booster_attack`, `booster_build`, `crystal_build`, `guild_build`, `military_build`, `military_star`.
  - Verified: `TestFullLobbyE2ERegisterLoginAuthGateChatAdminBuffAndLogoutPush` (test E2E trên Postgres thật + `Catalog` thật, kiểm chứng cả lưu `C79`/`C88` qua reconnect và đẩy ngắt WS tức thì khi `/api/logout`) và toàn bộ `cd server-go && make check` pass.
