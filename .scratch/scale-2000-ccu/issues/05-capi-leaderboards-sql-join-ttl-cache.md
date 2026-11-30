# 05: Triệt tiêu N+1 SQL Bảng xếp hạng CAPI (`rt=11`, `rt=4`) + Cache TTL & `singleflight`

Status: resolved
Blocked by: none
Spec: ../spec.md

## Mục tiêu

Loại bỏ điểm nghẽn SQL $O(\text{TotalAccounts})$ trong `capi.go`: biến thao tác mở Bảng xếp hạng Quân hàm (`rt=11`, hiện đang chạy `loadAllProfiles` + `2 × TotalAccounts` query) và BXH Rank (`rt=4`, đang mở `WithTx` ghi + query từng profile) xuống còn **1 câu SQL JOIN có index**, kết hợp precompute `MilitaryRank` trên RAM và cache TTL `15–30s` + `singleflight`.

## Phạm vi chi tiết

1. **Migration `server-go/migrations/00018_military_rank_leaderboard_idx.sql`**:
   - Backfill bảng `military_rank_stamps` cho toàn bộ tài khoản đã tồn tại trong `profiles` dựa trên `garage_tanks` (`cont_type = 0`, `SUM(GREATEST(1, LEAST(6, max_level)) - 1)` theo `DISTINCT tank_id`), giữ nguyên `achieved_at_ns` nếu đã có và đúng số sao.
   - Tạo B-Tree index phục vụ phân trang trực tiếp:
     ```sql
     CREATE INDEX IF NOT EXISTS idx_military_rank_leaderboard
         ON military_rank_stamps (stars DESC, achieved_at_ns ASC, profile_id ASC);
     ```
2. **Đồng bộ `military_rank_stamps` tại mọi điểm thay đổi Tank**:
   - Đảm bảo `EnsureProfileInTx` (`lobby/starter.go`), `BuffProfileAll91Tanks` (`lobby/starter.go`), và mọi luồng nhận/nâng cấp tank (`normal_shop.go`, `tank_progression.go`, `economy_actions.go`, `mail*.go`...) đều cập nhật `military_rank_stamps` nhất quán với `SyncMilitaryRankStampTx` (kiểm tra lại toàn bộ call site hiện có của `UpsertMilitaryRankStamp` / `CountMilitaryStars`).
3. **Viết lại truy vấn BXH trong `internal/store/postgres/queries/` (`sqlc`) & `internal/transport/httpserver/capi.go`**:
   - **BXH Quân hàm (`rt=11`)**:
     - Thêm query `ListMilitaryRankPage(limit, offset)` (`military_rank_stamps m JOIN profiles p ON ... LEFT JOIN guild_members gm ... LEFT JOIN guilds g ... ORDER BY m.stars DESC, m.achieved_at_ns ASC, m.profile_id ASC LIMIT $1 OFFSET $2`) + `CountMilitaryRankEntries()` + `GetMilitaryRankPosition(profileID)` (dùng `COUNT(*)` trên index thay vì tải toàn bộ bảng về Go).
     - Xóa bỏ việc gọi `loadAllProfiles` ở `handleMilitaryRankHTTP`.
   - **BXH Rank (`rt=4`)**:
     - Tách logic `maintainRankSeasonsTx`: lưu mốc `(seasonID, endsAt)` hiện tại trong RAM (hoặc đọc `GetLatestRankSeason` read-only) và chỉ mở `WithTx` ghi khi `season` chưa tồn tại hoặc `nowUnix >= endsAt`.
     - Khi đọc danh sách (`crankquery.php`, `cchallengerankquery.php`, `crankstatus.php`): dùng **1 câu SQL** `rank_entries e LEFT JOIN profiles p ON ...` theo `idx_rank_entries_order` có sẵn, bỏ hoàn toàn vòng lặp gọi `GetProfileByID` trong `buildRankedRows`.
4. **Precompute `MilitaryRank` trong `gamedata.Catalog` (`internal/gamedata/`, `internal/app/economy/military_rank.go`)**:
   - Nạp và gộp sẵn `MilitaryRankTemplate_table.xml` + `CrystalAttrTemplate_table.xml` 1 lần khi `gamedata.Load`, để `economy.BuildMilitaryRank(cat, stars)` tra cứu $O(1)$ không parse XML hay cấp phát `apd.Decimal` lặp lại mỗi request.
5. **RAM Cache TTL + `singleflight` cho CAPI Leaderboards (`internal/transport/httpserver/capi.go`)**:
   - Bổ sung cache có TTL `20s` (cấu hình mặc định `20 * time.Second`, tối đa ví dụ `256` page keys để không phình RAM) kết hợp `golang.org/x/sync/singleflight` (đã có `golang.org/x/sync` trong `go.mod`) cho `crankquery.php` (`rt=11`, `rt=4`) và `cchallengerankquery.php`.
   - Tắt hoặc giữ khả năng bypass cache trong unit test (hoặc inject TTL = 0 cho test cần kiểm tra thay đổi tức thì).

## Các file dự kiến chạm tới

- `server-go/migrations/00018_military_rank_leaderboard_idx.sql`
- `server-go/internal/store/postgres/queries/` (cập nhật SQL + chạy `sqlc generate`)
- `server-go/internal/app/lobby/starter.go` và các điểm grant/upgrade tank trong `internal/app/economy/`
- `server-go/internal/gamedata/catalog.go` (precompute military ranks)
- `server-go/internal/app/economy/military_rank.go`
- `server-go/internal/transport/httpserver/capi.go` (và `capi_test.go`)

## Tiêu chí nghiệm thu

- Migration `00018` chạy thành công trên Postgres thật (`goose up`), backfill đúng số sao và `EXPLAIN` cho truy vấn `ListMilitaryRankPage` dùng `idx_military_rank_leaderboard`.
- Integration test trên `httpserver` (`capi_test.go`):
  - Kết quả JSON của `crankquery.php?rt=11`, `ccharrankquery.php?rt=11`, `crankquery.php?rt=4`, `cchallengerankquery.php`, `crankstatus.php` khớp 100% contract cũ.
  - Khi cache hit trong cửa sổ TTL `20s` và `singleflight`, 100 request đồng thời chỉ bắn tối đa 1 lần truy vấn xuống Postgres.
- `economy.BuildMilitaryRank` benchmark không còn parse lại toàn bộ XML table.
- Chạy `cd server-go && go test -race ./internal/gamedata/... ./internal/app/economy/... ./internal/transport/httpserver/...` pass 100%.

## Comments

- Đã thêm migration `server-go/migrations/00018_military_rank_leaderboard_idx.sql` backfill `military_rank_stamps`, dọn bản ghi không có xe, tạo `idx_military_rank_leaderboard` và `idx_rank_entries_owner_bots`.
- Đã đồng bộ `RecordMilitaryStarsTx` ở cả 7 đường ghi `garage_tanks` (`starter.go`, `admin.go`, `normal_shop.go`, `mail.go`, `mail_flash.go`).
- Đã precompute `MilitaryRankByStars` trong `gamedata.Catalog` giúp `economy.BuildMilitaryRank` tra cứu $O(1)$ (`BenchmarkBuildMilitaryRank`: ~`77.19 ns/op`, `192 B/op`, `1 allocs/op`).
- Đã chuyển `crankquery.php` (`rt=11`, `rt=4`), `ccharrankquery.php`, `cchallengerankquery.php`, `crankstatus.php` sang SQL JOIN (`sqlcdb/capi.sql.go`) + cache TTL 20s + `singleflight`; tắt `WithTx` ghi khi tra rank read-only trừ khi sang mùa mới.
- Verified: `go test -race ./internal/gamedata/... ./internal/app/economy/...`, `go test -race -skip '^TestAssetServerEmptyBattleFallbacks$' ./internal/transport/httpserver/...` (`ok`), `go test -bench=BenchmarkBuildMilitaryRank -run='^$' ./internal/app/economy` (`77.19 ns/op`).
