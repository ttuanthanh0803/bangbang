# Spec: Tối ưu & Hardening BangBang Go Server đạt 2.000 CCU (Homelab + Cloudflare Tunnel + VPS TCP Gateway)

> Tài liệu thiết kế chi tiết được chốt sau phiên `/grill-me` ngày 2026-11-29.
> **Trạng thái**: Implemented & Verified (Tickets 01–07 hoàn tất và đã nghiệm thu).

## 1. Mục tiêu & Hiện trạng (Context & Audit)

- **Mục tiêu tải thực tế**: Phục vụ **~2.000 CCU** ổn định trên **1 node Homelab** (`8 vCPU / 16 GB RAM`, single-process Go + PostgreSQL cục bộ) theo [ADR-0007](../../docs/adr/0007-single-process-topology.md) và định hướng **Flash-first** theo [ADR-0009](../../docs/adr/0009-flash-first-transport.md).
- **Benchmark Combat nền tảng đã đo thực tế trên code hiện tại**:
  - Chạy `cd server-go && go test -v ./internal/domain/tanks -run TestLoad2000CCU4v4Profile` (250 phòng 4v4 = 2.000 actor, map nạp sẵn, chưa bật Bot AI): đạt **`p50 = 98.61µs`**, **`p99 = 350.71µs`** (`max = 3.61ms`), chiếm **< 2%** quỹ thời gian tick `20ms`.
  - Kết luận: Tầng mô phỏng `Arena` và toán học `apd.Decimal` **không phải bottleneck**. Toàn bộ **791 vị trí dùng `apd.Decimal`** across 91 tank và các golden trace parity (`testdata/golden/combat/*.trace.json`) phải được **giữ nguyên 100%** để bảo toàn parity với Python oracle ([ADR-0005](../../docs/adr/0005-tiered-parity-with-python-oracle.md)).

### 6 Bottleneck thực tế cản trở mốc 2.000 CCU

| # | Bottleneck | File / Symbol hiện trạng | Tác động ở quy mô thực tế |
|---|---|---|---|
| **B1** | **Bão broadcast $O(N^2)$ & trần cứng ~480 CCU ở `rooms.Hub`** | `internal/app/rooms/hub.go` (`broadcastPresenceLocked`, `snapshotLocked`, `Unregister`), `internal/app/lobby/rooms_bridge.go` (`flushRoomEventsWithOpts`, `msg 60006/60007`), `internal/protocol/rooms.go` (`RoomsV1MaxReplyBytes = 60000`), `internal/session/cache.go` (`MintGameToken`) | Mỗi thao tác phòng phát `presence_changed` cho toàn bộ $N$ user; `flushRoomEventsWithOpts` gọi `Snapshot()` cho cả $N$ user (kể cả Flash TCP không dùng `S60007`); ~480 CCU vượt 60KB JSON gây rớt socket; `h.peers` không bao giờ xóa peer offline; `MintGameToken` quét full 3 map dưới write-lock. |
| **B2** | **Mô hình Cloudflare Tunnel + Flash TCP, gom nhầm IP & lỗ hổng `/admin`** | `internal/transport/httpserver/auth.go` (`ClientIP`), `internal/transport/httpserver/router.go` (`isLoopbackRequest`, `/api/admin/buff-91`), `internal/transport/tcpbridge/server.go`, `internal/transport/wsbridge/handler.go` (`connectHist`), `internal/config/config.go` (`EffectiveAdvertiseHost`) | Flash `Socket` (`:49119`, `:41843`) không chạy qua Cloudflare Tunnel HTTP ra Internet (chỉ chạy được trong LAN vì `EffectiveAdvertiseHost` điền IP LAN); qua `cloudflared`, `r.RemoteAddr` là `127.0.0.1` nên 2.000 người dùng chung bucket 10 login/phút -> khóa sạch; `/api/admin/buff-91` qua `cloudflared` vượt qua `isLoopbackRequest`; `tcpbridge` thiếu PROXY protocol và rate/conn limit theo IP; `wsbridge.connectHist` không dọn IP cũ. |
| **B3** | **`panic` sập cả process khi frame > 64KB & bão Sảnh Flash** | `internal/protocol/frame.go` (`EncodeFrame`), `internal/session/client_session.go` (`readLoop`, `writeLoop`), `internal/transport/tcpbridge/server.go` (`handleConn`), `internal/app/lobby/rooms_bridge.go` (`handleHallDisplay`, `hallWatchers`) | `EncodeFrame` gọi `panic` nếu frame > 65.535 bytes mà socket goroutines không có `recover()`; `S1724` (`EncodeHallDisplayList`) đóng gói không giới hạn số phòng chờ; `hallWatchers` vẫn nhận `AddPlayerList`/`DelPlayerList` khi người chơi đã vào phòng/trận. |
| **B4** | **N+1 SQL ở BXH CAPI, lặp query Login & Chat** | `internal/transport/httpserver/capi.go` (`handleMilitaryRankHTTP`, `handleRankedHTTP`, `loadAllProfiles`), `internal/app/lobby/handler.go` (`loadSnapshot`), `internal/app/chat/service.go` (`HandleMessage`), `internal/config/config.go` (`DBMaxConns = 25`) | `rt=11` gọi `loadAllProfiles` + `2×TotalAccounts` query mỗi click; `rt=4` mở `WithTx` đọc và query từng profile; 1 lần login `C56 -> C72 -> C165` chạy ~35–40 query tuần tự; mỗi tin chat `C450` query lại profile + mute; pool 25 conns dễ nghẽn. |
| **B5** | **Đỉnh RAM (OOM) khi Login Burst bởi Argon2id 64 MiB** | `internal/app/auth/password.go` (`DefaultHasher`: `Memory = 64*1024` KiB) | 200 người đăng nhập/đăng ký cùng lúc cấp phát tức thời `200 × 64 MiB = 12.8 GB` RAM $\rightarrow$ Linux OOM Killer giết process. |
| **B6** | **Tái cấp phát Map JSON, lưới A\* Bot AI & `TableRow` Clone** | `internal/domain/geometry/battle_map.go` (`LoadBattleMap`), `internal/domain/bots/navigation.go` (`NewNavigation`), `internal/app/economy/military_rank.go` (`BuildMilitaryRank`), `internal/gamedata/catalog.go` (`TableRow`) | Mở mỗi trận giải mã lại JSON map và dựng lại lưới A\* từ đầu; `BuildMilitaryRank` parse lại toàn bộ XML + Decimal mỗi lần gọi; `TableRow` gọi `maps.Clone` trên mọi tra cứu chỉ-đọc trong combat/bot tick 50Hz. |

---

## 2. Non-goals

- **Không chuyển sang multi-node / Redis / NATS** trong đợt tối ưu này (giữ single-process + local PostgreSQL theo ADR-0007).
- **Không thay thế `apd.Decimal`** trong `internal/domain/` (giữ bit-exact parity với Python oracle cho 91 tank theo ADR-0005 và `AGENTS.md`).
- **Không phát triển thêm UI/tính năng cho HTML5 client** (`www/html5/`) ngoài việc giữ nguyên tương thích cho bộ integration test `wsbridge` hiện có (ADR-0009).

---

## 3. Các quyết định đã chốt (Design Decisions)

| ID | Quyết định | Lý do / Ràng buộc |
|---|---|---|
| **D1** | **Mục tiêu 2.000 CCU trên 1 node Homelab (8 vCPU / 16GB RAM)** | Khớp ADR-0007; ưu tiên tối ưu lock contention, SQL, RAM burst, và giao thức Flash. |
| **D2** | **Mạng Hybrid: Cloudflare Tunnel cho HTTP (`:19083`) + VPS nhẹ nối WireGuard cho Flash TCP (`:49119`, `:41843`)** | Giữ Cloudflare Tunnel + R2 đang chạy ổn cho HTTP/Assets; VPS nhẹ (HAProxy/Nginx stream với PROXY protocol v1/v2) cung cấp Public IP tĩnh cho raw TCP Socket của Flash. |
| **D3** | **Nhận diện IP thật qua `TrustedProxies` & khóa chặt `/admin` khỏi Tunnel** | `CF-Connecting-IP`/`X-Forwarded-For` chỉ tin cậy khi `RemoteAddr` thuộc `BB_TRUSTED_PROXIES`. Mọi request chứa proxy headers bị từ chối ở `/admin/*` & `/api/admin/*` dù đi qua `127.0.0.1`; `/api/admin/buff-91` phải kiểm tra thêm `AdminKey`. |
| **D4** | **Flash-first ở Production; giữ `/html5/ws` cho test, sửa `S60007` theo cờ opt-in** | Chỉ session có gửi `C60006` mới được đánh dấu nhận `S60007` (`RoomsV1Reply`), giới hạn danh sách `Online` tối đa 100 người. Không phát `presence_changed` toàn cục; dùng `dirtyPeers` $O(k)$ và dọn `h.peers` offline. |
| **D5** | **Chống sập 64KB & tối ưu Sảnh Flash (`S1724`, `hallWatchers`)** | Bọc `recover()` toàn bộ socket goroutines; `S1724` giới hạn tối đa 300 phòng (ưu tiên phòng chờ còn chỗ); tự động tắt `hallWatchers` khi vào phòng/queue/trận. |
| **D6** | **Triệt tiêu N+1 SQL + Cache TTL 15–30s + `singleflight` + `pgx.Batch` + Pool 80** | Thêm migration `00018_military_rank_leaderboard_idx.sql` để BXH Quân hàm & Rank chạy trong 1 câu SQL `JOIN` có index, bọc ngoài bởi TTL cache + `singleflight`; `loadSnapshot` dùng `pgx.Batch` & tái sử dụng qua `C56->C72->C165`; cache ngắn hồ sơ chat/mute; `DBMaxConns = 80`. |
| **D7** | **Giới hạn đồng thời Argon2id bằng Semaphore** | Giữ nguyên tham số Argon2id (`64 MiB`, `t=2`, `p=1`), giới hạn `BB_AUTH_HASH_CONCURRENCY` (mặc định `runtime.NumCPU()`, timeout 3s) để trần RAM burst tối đa ~512 MiB trên 8 vCPU. |
| **D8** | **Giữ nguyên `apd.Decimal`; chỉ cache dữ liệu tĩnh & tối ưu đọc `Catalog`** | Cache `BattleMapData`, lưới tĩnh `bots.Navigation` (copy-on-write khi vỡ tường), bảng `MilitaryRank` precomputed, và thêm `Catalog.TableRowRef` không clone cho luồng chỉ-đọc. |

---

## 4. Kiến trúc triển khai mạng Production

```mermaid
flowchart LR
    P["Flash Player / Browser"] -->|"HTTPS (:443) - Web/Auth/CAPI"| CF["Cloudflare Edge + R2 Assets"]
    CF -->|"cloudflared (127.0.0.1) + CF-Connecting-IP"| GO_HTTP["Go HTTP (:19083) - TrustedProxies"]
    P -->|"Raw TCP :49119 / :41843"| VPS["VPS nhẹ Public IP (HAProxy/Nginx Stream + PROXY protocol)"]
    VPS -->|"WireGuard Tunnel (10.x.x.x)"| GO_TCP["Go tcpbridge (:49119 / :41843) - Per-IP Guard"]
    GO_HTTP --> PG["Local PostgreSQL (max_conns >= 120, pgxpool = 80)"]
    GO_TCP --> PG
    ADMIN["Admin SSH Tunnel (127.0.0.1 trực tiếp, không Proxy headers)"] --> GO_HTTP
```

---

## 5. Thiết kế chi tiết theo phân hệ

### 5.1. Mạng, Proxy IP, `/admin` Hardening & TCP Guard (Ticket 01)
- **Cấu hình mới trong `internal/config/config.go`**:
  - `BB_TRUSTED_PROXIES` / `--trusted-proxies`: chuỗi CIDR phân cách dấu phẩy (ví dụ `127.0.0.1/32,::1/128,10.66.66.0/24`). Mặc định rỗng (`""`) — chỉ tin proxy headers khi cấu hình tường minh.
  - `BB_TCP_PROXY_PROTOCOL` / `--tcp-proxy-protocol` (bool, default `false`): bật parse header PROXY protocol v1 (`PROXY TCP4 ...`) / v2 (binary signature `\x0D\x0A\x0D\x0A\x00\x0D\x0A\x51\x55\x49\x54\x0A`) **chỉ khi** `RemoteAddr` của kết nối TCP thuộc `TrustedProxies` (fallback an toàn nếu kết nối đến từ LAN nội bộ không kèm header chỉ dùng khi cấu hình rõ hoặc tách port riêng; khuyến nghị bật PROXY protocol đồng nhất trên listener khi mọi traffic từ VPS đi qua HAProxy/Nginx stream).
  - `BB_TCP_MAX_CONNS_PER_IP` / `--tcp-max-conns-per-ip` (int, default `30`).
  - `BB_TCP_CONNECT_RATE_PER_MIN` / `--tcp-connect-rate-per-min` (int, default `60`).
- **HTTP IP & `/admin` Guard**:
  - `ClientIPWithTrustedProxies`: kiểm tra `r.RemoteAddr` có nằm trong `TrustedProxies` không; nếu có, ưu tiên `CF-Connecting-IP` (1 IP hợp lệ), sau đó `X-Forwarded-For`, cuối cùng `X-Real-IP`.
  - `isDirectLoopbackAdminRequest(r)`: yêu cầu **cả hai**: `r.RemoteAddr` là loopback **VÀ** request **không chứa** bất kỳ header proxy nào (`CF-Connecting-IP`, `Cf-Ray`, `X-Forwarded-For`, `X-Real-IP`, `Forwarded`).
  - `POST /api/admin/buff-91` bổ sung kiểm tra `X-Admin-Key` (dùng `subtle.ConstantTimeCompare` với `AdminKey` như `SocialAdminHandler`).
- **Per-IP Guard trên `tcpbridge` & dọn `connectHist`**:
  - Áp dụng `acquireIPSlot` / `releaseIPSlot` cho cả `:49119` và `:41843` (`ServePolicy`), kèm background cleanup (hoặc cleanup định kỳ mỗi 1 phút) xóa IP hết hạn khỏi `connectHist` trên cả `tcpbridge` và `wsbridge`.

### 5.2. Bảo vệ Socket Goroutines, Frame > 64KB & Sảnh Flash (Ticket 02)
- **Panic Recovery & Safe Frame Encoding**:
  - Bọc `defer func() { if rec := recover(); rec != nil { ... } }()` trong `ClientSession.readLoop`, `ClientSession.writeLoop`, `tcpbridge.Server.handleConn`, và `tcpbridge.handlePolicyConn`. Log stack trace qua `slog.Error` và đóng kết nối sạch sẽ, không làm sập process.
  - Bổ sung `protocol.EncodeFrameSafe(msgID uint16, payload []byte) ([]byte, error)` (trả `protocol.ErrFrameTooLarge` thay vì `panic`), hoặc dùng `AppendFrame` và kiểm tra kích thước trước khi ghi ở các hàm encoder trả về danh sách động (`EncodeHallDisplayList`, `EncodeInventoryList`, `EncodeGaragePayload`).
- **Giới hạn `S1724` (`handleHallDisplay`)**:
  - Trước khi encode `S1724`, lọc/sắp xếp danh sách phòng chờ từ `s.roomHub.ListRooms()`: ưu tiên phòng còn chỗ trống (`HumanCount < MaxPlayers`), không mật khẩu, sau đó cắt tối đa **300 phòng** (vừa đảm bảo gói `S1724` luôn dưới ~18KB < 64KB, vừa tránh đơ UI Flash).
- **Quản lý `hallWatchers` thông minh**:
  - Gọi `s.setHallWatcher(profileID, false)` ngay khi người chơi tạo phòng, vào phòng, tham gia hàng đợi Rank/PvP, hoặc bắt đầu trận Solo PvE / World Boss / Shared Match.

### 5.3. Xóa trần 480 CCU, Tối ưu `rooms.Hub` & `session.Cache` (Ticket 03)
- **Tách riêng kênh `RoomsV1` (`S60007`)**:
  - Thêm `roomsV1Subscribed map[*session.ClientSession]bool` vào `lobby.Service` (được dọn khi `clearConnToken`). Chỉ bật `true` khi session nhận được `MsgCRoomsV1Request` (`C60006`).
  - Trong `flushRoomEventsWithOpts`, bỏ qua việc gọi `s.roomHub.Snapshot()` và không gửi `S60007` cho session không nằm trong `roomsV1Subscribed` (tất cả Flash TCP client).
  - Trong `rooms.Hub.snapshotLocked`, giới hạn mảng `Online` tối đa **100** phần tử (ưu tiên peer đang ở `"lobby"` trước) để `EncodeRoomsV1Reply` không bao giờ chạm ngưỡng `60000` bytes; nếu lỗi encode vẫn xảy ra thì chỉ log warn chứ không đóng kết nối trong `HandleFrame`.
- **Cơ chế `dirtyPeers` $O(k)$ thay cho quét $O(N)$**:
  - Gỡ bỏ `h.broadcastPresenceLocked()` khỏi `Register`, `UpdatePeer`, `Unregister`, `changedLocked`, `leaveLocked` (Flash client không dùng `S60007` presence list; các event thay đổi trong cùng phòng đã đi qua `broadcastRoomLocked` hoặc `broadcastHallDelta` riêng). Nếu cần hỗ trợ test/HTML5 nhận `presence_changed`, chỉ push cho các peer đang subscribe `RoomsV1` (hoặc cập nhật khi client poll `action: "online"/"status"`).
  - Thêm `dirtyPeers map[int64]struct{}` trong `rooms.Hub`: bất cứ khi nào `emitLocked(pid, ev)` ghi event vào `peer.events`, đánh dấu `h.dirtyPeers[pid] = struct{}{}`.
  - Thêm `Hub.DrainDirtyEvents(maxPerPeer int) map[int64]DirtyPeerEvents`: chỉ duyệt các `pid` trong `dirtyPeers` (đã sort để deterministic), giảm `flushRoomEvents` từ $O(N)$ xuống $O(k)$ với $k$ là số peer thực sự có sự kiện mới.
- **Garbage Collection `h.peers` & `session.Cache`**:
  - Trong `rooms.Hub.Unregister` và `Sweep`: nếu `peer` đã `!peer.connected`, không còn nằm trong `h.membership`, `h.queue`, `h.reserved`, `h.pvpQueueByPeer`, `h.pvpReserved` và không có invite còn hạn liên quan, xóa `delete(h.peers, profileID)`.
  - Trong `session.Cache.MintGameToken`: bỏ lệnh gọi `c.pruneExpiredLocked(now)` đồng bộ trong lock; thêm goroutine ticker nền (mỗi `30s`) trong `bootstrap.Run` gọi `cache.PruneExpired(clk.Now())`.

### 5.4. Chống OOM Login Burst & Nâng DB Pool (Ticket 04)
- **Argon2id Concurrency Semaphore (`internal/app/auth/`)**:
  - Thêm `HashConcurrency int` (flag `--auth-hash-concurrency`, env `BB_AUTH_HASH_CONCURRENCY`, default `runtime.NumCPU()`, tối thiểu `1`, khuyến nghị `8` trên 8 vCPU = max `512 MiB` RAM cho Argon2id) và `HashWaitTimeout` (`3s`).
  - Trong `Register`, `Login`, `ResetPassword`: acquire token từ semaphore trước khi gọi `Hash` / `VerifyPassword` (tôn trọng `ctx.Done()` và `3s` timeout). Nếu quá tải timeout, trả HTTP `503 Service Unavailable` với JSON `ResponseBody{Success: false, Message: "Máy chủ đang bận xử lý đăng nhập, vui lòng thử lại sau vài giây."}`.
- **DB Connection Pool (`internal/config/config.go`, `internal/store/postgres/db.go`)**:
  - Nâng mặc định `DBMaxConns` từ `25` lên **`80`** (và cập nhật tài liệu khuyến nghị `max_connections >= 120` ở Postgres).

### 5.5. Triệt tiêu N+1 SQL Bảng xếp hạng CAPI & Cache TTL (Ticket 05)
- **Migration `server-go/migrations/00018_military_rank_leaderboard_idx.sql`**:
  - Backfill `military_rank_stamps` cho mọi `profiles` chưa có hoặc bị lệch sao từ `garage_tanks` (tính `SUM(GREATEST(1, LEAST(6, max_level)) - 1)` theo từng `(profile_id, tank_id)` có `cont_type = 0`).
  - Tạo index:
    ```sql
    CREATE INDEX IF NOT EXISTS idx_military_rank_leaderboard
        ON military_rank_stamps (stars DESC, achieved_at_ns ASC, profile_id ASC);
    ```
  - Đồng bộ cập nhật `military_rank_stamps` trong cùng transaction tại tất cả nơi thêm tank hoặc tăng cấp tank (`EnsureProfileInTx`, `BuffProfileAll91Tanks`, `normal_shop.go`, `tank_progression.go`).
- **Tối ưu SQL `capi.go` (`sqlc`)**:
  - `rt=11` (`crankquery.php`, `ccharrankquery.php`): Thay `loadAllProfiles` + loop `ListGarageTanksByProfile` + `GetMilitaryRankStamp` bằng **1 câu SQL JOIN** trên `military_rank_stamps JOIN profiles` kèm `ORDER BY m.stars DESC, m.achieved_at_ns ASC, m.profile_id ASC LIMIT $1 OFFSET $2`, cùng query `ROW_NUMBER()` hoặc `COUNT(*)` cho thứ hạng cá nhân (`ccharrankquery.php`).
  - `rt=4` (`crankquery.php`, `crankstatus.php`, `cchallengerankquery.php`, `ccharrankquery.php`): Tách logic `maintainRankSeasonsTx` chỉ chạy write transaction khi chưa có season hiện tại hoặc đã qua `ends_at` (cache `currentSeason` trong RAM theo `ends_at`); các lượt đọc còn lại chạy **1 câu `LEFT JOIN profiles`** trực tiếp không cần `WithTx` và không loop `GetProfileByID`.
- **Precompute `MilitaryRank` & RAM Cache TTL**:
  - Precompute bảng ngưỡng `MilitaryRankTemplate` + `CrystalAttrTemplate` vào `gamedata.Catalog` lúc load để `economy.BuildMilitaryRank` tra cứu trong $O(1)$.
  - Bổ sung lớp `leaderboardCache` (`TTL = 20s` + `golang.org/x/sync/singleflight`) trong `httpserver` cho `crankquery.php` (`rt=11`, `rt=4`) và `cchallengerankquery.php`.

### 5.6. Tối ưu `loadSnapshot` (`pgx.Batch`), Chat Cache & Tài nguyên tĩnh Combat/Bot (Ticket 06)
- **Batch & Tái sử dụng `loadSnapshot` (`internal/app/lobby/`)**:
  - Gom các câu `SELECT` độc lập trong `loadSnapshot` (`GetProfileByID`, `ListGarageTanksByProfile`, `ListInventoryItemsByProfile`, `ListProfileSettingsByProfile`, `GetPvEStamina`, `GetPvEProgress`, rank brief) vào 1 `pgx.Batch` (giảm từ ~8 round-trip xuống 1 round-trip).
  - Trong chuỗi handshake đăng nhập `C56 (MsgCEnterWorld) -> C72 (MsgCClientReady) -> C165 (MsgCFinalSync)` của 1 `ClientSession`, tái sử dụng snapshot/profile vừa nạp (hoặc giữ short-lived per-session snapshot cache hết hạn ngay sau `C165`) để giảm 3 lần load trùng lặp xuống còn 1 lần.
- **Chat Metadata Cache (`internal/app/chat/service.go`)**:
  - Thêm cache ngắn hạn trên RAM (`TTL = 30s`, max entries bounded hoặc cleanup cùng `rates`) lưu `senderProf` (`Name`, `CharUuid`, `VipLevel`) và `MutedUntilSec` để tránh 2 query DB trên mỗi tin nhắn `C450`. Cung cấp hook `InvalidateProfile(profileID)` gọi khi admin mute/unmute hoặc người chơi đổi tên (`C75`).
- **Tài nguyên tĩnh Combat/Bot (`gamedata`, `geometry`, `bots`)**:
  - `gamedata.Catalog`: thêm `TableRowRef(filename string, keys map[string]string) (Row, error)` trả trực tiếp `Row` read-only không gọi `maps.Clone` (dùng cho các caller trong `domain/` và `gamedata/` cam kết chỉ đọc, giữ nguyên `TableRow` trả defensive clone cho các test/caller bên ngoài).
  - `geometry`: cache cấu trúc `BattleMapData` đã parse từ JSON theo `mapID` (immutable shared template); `NewBattleMap` vẫn giữ state tường phá hủy độc lập cho từng `Arena` nhưng không phải `json.Unmarshal` lại mỗi trận.
  - `bots.Navigation`: tách dữ liệu tĩnh precomputed (`staticWalkable`, `staticNeighborEdges`, `staticCompID`, `staticCompNodes`, `staticCompSets`) cache theo `mapID` (dùng `sync.Once` / read-only template). Mỗi trận trỏ vào bản tĩnh dùng chung nếu map chưa vỡ tường, và chỉ copy-on-write sang map cục bộ khi `RemoveObstacles()` được gọi.

---

## 6. Danh mục Issues & Thứ tự phụ thuộc

| Ticket | Nội dung | Blocked by | Trạng thái |
|---|---|---|---|
| [01-proxy-ip-admin-hardening-tcp-guard.md](issues/01-proxy-ip-admin-hardening-tcp-guard.md) | `TrustedProxies`, `/admin` chống bypass qua Tunnel, PROXY protocol & Per-IP Guard trên `tcpbridge` | `none` | `ready-for-agent` |
| [02-socket-panic-recovery-frame-bounds-hall-caps.md](issues/02-socket-panic-recovery-frame-bounds-hall-caps.md) | `recover()` socket goroutines, `EncodeFrameSafe`, giới hạn `S1724` (300 phòng), auto-unwatch `hallWatchers` | `none` | `ready-for-agent` |
| [03-rooms-hub-dirty-events-presence-gc.md](issues/03-rooms-hub-dirty-events-presence-gc.md) | Opt-in `S60007`, cap `Online`, `dirtyPeers` $O(k)$, GC `h.peers` offline, background prune `session.Cache` | `none` | `ready-for-agent` |
| [04-auth-argon2id-semaphore-db-pool.md](issues/04-auth-argon2id-semaphore-db-pool.md) | Semaphore giới hạn Argon2id chống OOM Login Burst, nâng `DBMaxConns = 80` | `none` | `ready-for-agent` |
| [05-capi-leaderboards-sql-join-ttl-cache.md](issues/05-capi-leaderboards-sql-join-ttl-cache.md) | Migration `00018`, SQL JOIN BXH Quân hàm & Rank, precompute `MilitaryRank`, TTL cache + `singleflight` | `none` | `ready-for-agent` |
| [06-lobby-snapshot-batch-chat-cache-static-nav.md](issues/06-lobby-snapshot-batch-chat-cache-static-nav.md) | `pgx.Batch` `loadSnapshot`, cache login `C56->C72->C165`, chat profile/mute cache, `TableRowRef`, static `BattleMapData` & `bots.Navigation` | `05` | `ready-for-agent` |
| [07-load-test-2000-ccu-elite-bots-lobby.md](issues/07-load-test-2000-ccu-elite-bots-lobby.md) | Load test 2.000 CCU bật `bots.PolicyElite`, load test `rooms.Hub` 2.000 peer, login burst test, runbook deploy VPS+Tunnel | `01, 02, 03, 04, 05, 06` | `ready-for-agent` |

> **Lưu ý song song hóa**: Các ticket `01`, `02`, `03`, `04`, `05` độc lập với nhau ở lớp code lõi (trừ cấu hình `internal/config/config.go` giao thoa nhẹ giữa `01` và `04`) nên có thể triển khai song song hoặc tuần tự theo thứ tự ưu tiên.

---

## 7. Tiêu chí nghiệm thu tổng thể

1. **Bảo mật & Mạng Production**:
   - Đứng sau Cloudflare Tunnel + HAProxy PROXY protocol, mỗi người chơi nhận đúng IP thật trong rate-limiter; 200 người login liên tiếp từ các IP khác nhau không bị khóa nhầm.
   - Mọi request đi qua Cloudflare Tunnel / Reverse Proxy (`CF-Connecting-IP` / `X-Forwarded-For` / `Cf-Ray`) tới `/admin/*` hoặc `/api/admin/*` bị từ chối `403`, kể cả khi chạy `--enable-admin-buff`; `/api/admin/buff-91` bắt buộc `AdminKey`.
2. **Hiệu năng 2.000 CCU**:
   - `TestLoad2000CCU4v4EliteBots` (250 phòng 4v4 có `bots.PolicyElite`): `p99` tick latency `< 5ms`, không rò goroutine.
   - `TestRoomsHub2000CCUNoBroadcastStorm` (2.000 peer đồng thời): không tràn 60KB `S60007`, không panic `S1724`, không kẹt lock `Hub.mu`, map `h.peers` trở về ~0 sau khi disconnect.
   - `TestAuthLoginBurstMemoryBound` (200 request login đồng thời): peak heap/RSS cho Argon2id bị chặn cứng theo semaphore, không OOM.
   - BXH CAPI (`rt=11`, `rt=4`) chỉ tốn tối đa 1 SQL query khi cache miss và `< 1ms` khi cache hit.
3. **Không suy giảm Parity**:
   - Toàn bộ test suite hiện hành (`go test -race ./...` và toàn bộ golden combat/bot/protocol parity tests) pass 100%.

## 8. Ghi chú hạ tầng: cổng 843 và gateway

- Flash xin policy file ở TCP `843` trước; gateway phải chuyển `843` và `41843` → Homelab `41843`, và `49119` → Homelab `49119`.
- Mọi kết nối TCP qua gateway hiện thấy IP nguồn `10.66.66.2` (chưa có PROXY protocol), nên Ticket 01 phải hỗ trợ PROXY v1/v2 và per-IP guard, rồi bật `send-proxy-v2` ở HAProxy.
- Ping game ≈ (máy chơi→gateway) + (gateway→Homelab). Oracle ~96ms đoạn sau; chuyển sang VPS Việt Nam bằng cách đổi A record `tcp`.
- Chi tiết cấu hình: [oracle-gateway-runbook.md](oracle-gateway-runbook.md).
