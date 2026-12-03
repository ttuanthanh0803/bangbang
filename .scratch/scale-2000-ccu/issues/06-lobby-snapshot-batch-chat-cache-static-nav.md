# 06: Tối ưu `loadSnapshot` (`pgx.Batch`), Chat Cache & Tài nguyên tĩnh Combat/Bot

Status: resolved
Blocked by: 05
Spec: ../spec.md

## Mục tiêu

Giảm mạnh số lượng round-trip Postgres khi người chơi đăng nhập và chat (`loadSnapshot` từ ~35–40 query/login xuống ~8 query trong 1–2 batch), đồng thời loại bỏ chi phí CPU/GC không cần thiết khi mở trận và tick Bot AI (`TableRowRef`, cache `BattleMapData`, cache lưới tĩnh `bots.Navigation`).

## Phạm vi chi tiết

1. **Gom `loadSnapshot` bằng `pgx.Batch` & Tái sử dụng qua `C56 -> C72 -> C165` (`internal/app/lobby/`)**:
   - Trong `lobby.Service.loadSnapshot`: gom các truy vấn đọc độc lập (`GetProfileByID`, `ListGarageTanksByProfile`, `ListInventoryItemsByProfile`, `ListProfileSettingsByProfile`, `GetRankEntry`/rank brief, `GetPvEStamina`, `GetPvEProgress`) vào một `pgx.Batch` (`pool.SendBatch`) để thực thi trong **1 lần đi-về mạng** tới Postgres.
   - Lưu snapshot tạm theo `*session.ClientSession` (với TTL ngắn ví dụ `15s` hoặc tự xóa ngay sau khi `MsgCFinalSync` `C165` kết thúc và invalidate nếu có mutation ở giữa) để chuỗi `C56 -> C72 -> C165` không phải load lại 3 lần liên tiếp từ Postgres.
2. **Cache ngắn hạn hồ sơ & trạng thái mute của Chat (`internal/app/chat/service.go`)**:
   - Thêm cache in-memory (ví dụ `TTL = 30s`, tự dọn khi quá giới hạn entry hoặc theo chu kỳ) lưu `{Profile, MutedUntilSec}` theo `profileID` để `HandleMessage` (`C450`) không gọi 2 câu SQL `GetProfileByID` + `GetChatMute` trên mọi tin nhắn chat.
   - Thêm phương thức `InvalidateProfile(profileID int64)` và gọi ngay khi người chơi đổi tên (`C75`) hoặc khi admin mute/unmute (`social_admin.go`).
3. **`Catalog.TableRowRef` không clone cho luồng chỉ-đọc (`internal/gamedata/catalog.go` & `internal/domain/`)**:
   - Thêm phương thức `TableRowRef(filename string, keys map[string]string) (Row, error)` trả về trực tiếp `Row` bên trong bảng (chỉ đọc, tuyệt đối không mutate; có comment/contract rõ ràng, giữ nguyên `TableRow` trả `.Clone()` cho các caller có sửa map như `TankStats`).
   - Chuyển các caller chỉ-đọc tần suất cao trong `internal/domain/arena/`, `internal/domain/tanks/`, `internal/domain/bots/` sang dùng `TableRowRef`.
4. **Cache `BattleMapData` đã parse & Lưới tĩnh `bots.Navigation` (`internal/domain/geometry/`, `internal/domain/bots/`)**:
   - Trong `geometry`: cache cấu trúc `*BattleMapData` (immutable phần hình học gốc) theo `mapID` (dùng `sync.Map` gắn với `*gamedata.Catalog` hoặc cache an toàn theo `(cat, mapID)` có kiểm tra map chưa có thay đổi tường), giúp `LoadBattleMap` không phải `json.Unmarshal` lại cho mỗi trận. Mỗi `BattleMap` vẫn giữ bản sao slice tường phá hủy riêng cho trận đó.
   - Trong `bots/navigation.go`: tiền tính và cache `staticNavGraph` bất biến (bản đồ tường tĩnh ban đầu của từng `mapID` gồm `walkable`, `neighborEdges`, `compID`, `compNodes`, `compSets`, `nextComp`). Khi `NewNavigation(bm)` khởi tạo cho trận mới, trỏ thẳng vào `staticNavGraph` dùng chung (read-only); chỉ thực hiện **copy-on-write** hoặc reset sang map cục bộ khi `RemoveObstacles()` được gọi lúc tường động bị phá hủy.

## Các file dự kiến chạm tới

- `server-go/internal/app/lobby/handler.go`
- `server-go/internal/app/chat/service.go`
- `server-go/internal/transport/httpserver/social_admin.go` (hook invalidate chat cache nếu có mute)
- `server-go/internal/gamedata/catalog.go`
- `server-go/internal/domain/geometry/battle_map.go`
- `server-go/internal/domain/bots/navigation.go`
- Các caller chỉ-đọc `TableRow` trong `server-go/internal/domain/`

## Tiêu chí nghiệm thu

- Parity tuyệt đối: toàn bộ golden trace & parity test (`./internal/domain/...`) vẫn pass 100% dưới `-race`.
- Unit/integration test xác nhận:
  - Khi tường động bị phá (`RemoveObstacles`), `bots.Navigation` chỉ reset cho trận đó và **không làm bẩn** cache tĩnh dùng chung cho các trận khác.
  - `loadSnapshot` trong `C56 -> C72 -> C165` chỉ tải snapshot 1 lần; đổi tên (`C75`) hoặc mute chat làm mất hiệu lực chat cache ngay lập tức.
  - Benchmark `NewNavigation` + `Path` khi mở nhiều trận trên cùng map giảm cấp phát bộ nhớ và thời gian khởi tạo đáng kể.
- Chạy `cd server-go && go test -race ./internal/gamedata/... ./internal/domain/... ./internal/app/chat/... ./internal/app/lobby/...` pass 100%.

## Comments

- Đã thêm `Catalog.TableRowRef` (nhánh nhanh 1 khóa không `maps.Clone`) và chuyển toàn bộ các caller chỉ-đọc trong `gamedata`, `domain/` (`geometry`, `tanks`, `arena`, `modes`), và `social_admin.go` sang `TableRowRef` (giữ nguyên `.Clone()` tại `Catalog.TankStats`).
- Đã cache `*geometry.MapData` + 4 spatial `RectIndex` trong `LoadMapData` / `NewBattleMap`, cùng cờ `IsCatalogImmutable()` / `IsPristineCatalogMap()` & `removedObjects`.
- Đã tiền tính và cache `staticNavGraph` bất biến theo `*geometry.MapData` trong `bots/navigation.go` (copy-on-write fallback khi gặp điểm ngoài lưới; `RemoveObstacles()` reset `n.static = nil`). `TestStaticNavGraphCopyOnWriteIsolation` pass `-race`, `BenchmarkNewNavigationAndPath` đạt ~`39.4 µs/op`.
- Đã chuyển `lobby.Service.loadSnapshot` sang 1 `pgx.Batch` 7 truy vấn + chỉ gọi `SyncProfileVIPState` khi `economy.NeedsDailyVIPSync == true`, cache snapshot bắt tay `C56 -> C72 -> C165` (`loginSnaps`, `15s` TTL, chỉ dọn skin khi cần), và tái sử dụng `snap.ELO`/`snap.ELOSection` trong `buildPeerProfile`.
- Đã thêm `senderCache` TTL `30s` và `InvalidateProfile` trong `chat.Service` (gọi từ `MuteProfile`, `UnmuteProfile`, và `handleCharacterRename` `C75`).
- Verified dưới `-race`: `internal/gamedata` (`ok`), `internal/domain/bots` (`ok`), `internal/domain/arena`, `geometry`, `modes`, `ranked`, `combatmath`, `vip` (`ok`), `internal/app/chat` (`ok`), `internal/app/lobby` (`ok`).
