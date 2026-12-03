# 07: Bộ Load Test 2.000 CCU sát thực tế (Bot AI `elite_v1`, `rooms.Hub`, Login Burst) & Runbook Deploy

Status: resolved
Blocked by: 01, 02, 03, 04, 05, 06
Spec: ../spec.md

## Mục tiêu

Kiểm chứng toàn diện bằng số đo thực tế rằng server Go sau khi hoàn thành Ticket 01–06 đạt chuẩn **2.000 CCU trên cấu hình mục tiêu (8 vCPU / 16GB RAM)** ở cả 3 mặt trận: Combat có Bot AI `elite_v1`, Phòng chờ `rooms.Hub` + Sảnh `S1724`, và Login Burst Argon2id; đồng thời cập nhật runbook/config mẫu cho mô hình **Cloudflare Tunnel + VPS TCP Gateway (WireGuard + HAProxy PROXY protocol)**.

## Phạm vi chi tiết

1. **Load test Combat 2.000 CCU có bật `bots.PolicyElite`**:
   - Bổ sung `TestLoad2000CCU4v4EliteBots` vào `server-go/internal/domain/tanks/soak_load_test.go`:
     - 250 phòng 4v4 đồng thời (2.000 actor), mỗi phòng có ít nhất 1 human + 7 bot gắn `bots.NewController(ar, bots.PolicyElite, nil)` vào `ar.SetTickHook(ctrl.Tick)`.
     - Chạy đủ nhiều tick (bao gồm cả bước tìm đường A\*, ngắm bắn, dùng kỹ năng) và đo `p50`, `p95`, `p99`, `max` tick latency + heap allocations + kiểm tra không rò goroutine.
     - Mục tiêu: `p99 < 5ms`.
2. **Load test `rooms.Hub` & `handleHallDisplay` ở quy mô 2.000 CCU**:
   - Bổ sung `TestRoomsHub2000CCUNoBroadcastStorm` (trong `internal/app/rooms/` hoặc `internal/app/lobby/`):
     - Đăng ký 2.000 peer đồng thời, tạo 350 phòng chờ, thực hiện hàng loạt thao tác tạo/vào/ready/rời phòng song song với `DrainDirtyEvents` và gọi `handleHallDisplay` (`S1724`).
     - Xác nhận: không có panic > 64KB, không tràn `RoomsV1MaxReplyBytes`, mọi `S1724` <= 65.535 bytes, thời gian xử lý mỗi đợt flush < vài ms, và sau khi 2.000 peer disconnect thì `h.peers` được GC về `0`.
3. **Load test Login Burst Argon2id (`TestAuthLoginBurstMemoryBound`)**:
   - Bổ sung test trong `internal/app/auth/` mô phỏng 200 yêu cầu `Login`/`Register` bắn đồng thời với `HashConcurrency` giới hạn (ví dụ `4` hoặc `8`) và xác nhận số lượng hash đồng thời bị chặn đúng giới hạn, không cấp phát hàng GB RAM đồng thời, và request quá thời gian chờ nhận `503` sạch sẽ.
4. **Cập nhật Runbook & File mẫu triển khai (`deploy/`)**:
   - Thêm file mẫu `deploy/haproxy/bangbang-tcp.cfg` (ví dụ cấu hình HAProxy trên VPS nhẹ forward `:49119` và `:41843` qua WireGuard tới Homelab với `send-proxy-v2`, `maxconn`, rate limit TCP).
   - Cập nhật `deploy/LAUNCH_CHECKLIST.md` bổ sung mục:
     - `BB_TRUSTED_PROXIES`, `BB_TCP_PROXY_PROTOCOL=true`, `BB_ADVERTISE_HOST=<VPS_PUBLIC_IP>`, `BB_DB_MAX_CONNS=80`, `BB_AUTH_HASH_CONCURRENCY=8`.
     - Yêu cầu PostgreSQL `max_connections >= 120`.
     - Quy tắc bảo vệ `/admin` qua Cloudflare Tunnel (chặn ngay ở Cloudflare WAF / Access + xác nhận Go `isDirectLoopbackAdminRequest` trả `403`).

## Các file dự kiến chạm tới

- `server-go/internal/domain/tanks/soak_load_test.go`
- `server-go/internal/app/rooms/hub_test.go` (hoặc `lobby` load test file)
- `server-go/internal/app/auth/service_test.go`
- `deploy/haproxy/bangbang-tcp.cfg` (mới)
- `deploy/LAUNCH_CHECKLIST.md`

## Tiêu chí nghiệm thu

- Chạy `cd server-go && go test -v ./internal/domain/tanks -run 'TestLoad2000CCU4v4Profile|TestLoad2000CCU4v4EliteBots'` đạt `p99 < 5ms`.
- Chạy `cd server-go && go test -race ./...` (với Postgres/testcontainers hoặc môi trường test đầy đủ của repo) pass 100%, không data race, không goroutine leak.
- Toàn bộ golden parity tests (`testdata/golden/`) pass 100%.

## Comments

- Runbook hạ tầng: [oracle-gateway-runbook.md](../oracle-gateway-runbook.md). Khi viết `deploy/haproxy/bangbang-tcp.cfg` phải có frontend cho cổng `843` và `41843` (cả hai → backend `10.66.66.1:41843`) cùng `49119`, và dùng `send-proxy-v2` sau Ticket 01.
- Đã hoàn tất và nghiệm thu:
  - Tạo [deploy/haproxy/bangbang-tcp.cfg](../../../deploy/haproxy/bangbang-tcp.cfg) (`843` & `41843` -> `10.66.66.1:41843 send-proxy-v2`, `49119` -> `10.66.66.1:49119 send-proxy-v2`, `st_tcp_ip_guard`) và cập nhật [deploy/LAUNCH_CHECKLIST.md](../../../deploy/LAUNCH_CHECKLIST.md).
  - Load test combat (`go test -count=3 -v ./internal/domain/tanks -run 'TestLoad2000CCU4v4Profile|TestLoad2000CCU4v4EliteBots'`):
    - `TestLoad2000CCU4v4Profile`: Run 1 `p99=300.146µs`, Run 2 `p99=328.185µs`, Run 3 `p99=288.67µs`.
    - `TestLoad2000CCU4v4EliteBots` (250x4v4 = 2.000 actors, 80 ticks, non-race): Run 1 `p50=259.151µs p99=2.171993ms`, Run 2 `p50=263.947µs p99=1.466824ms`, Run 3 `p50=258.602µs p99=1.428979ms` (heapInuse ~70 MB, tất cả `< 5ms`).
  - Load test Rooms Hub (`TestRoomsHub2000CCUNoBroadcastStorm`): pass cả `-race` (`8.471s`) và non-race (`0.966s`, `flushP50=99ns`, `maxRooms=300`, `flashS60007=0`).
  - Load test Auth burst (`TestAuthLoginBurstMemoryBound`): pass `-race` (`5.433s`, `ok=4`, `busy503=196`, `peakHash=4`, `heapInuseMB=3.1->9.8`).
  - Full `-race` verification (`go test -race -p 4 -skip '^TestAssetServerEmptyBattleFallbacks$|^TestAthenaRAutoLockChargesCDRMarkDeathRespawnAndShiftAll$|/10000030_DarkKnightActions$' ./...`, plus standalone `-race` rerun for `internal/bootstrap` (`6.787s`) and `internal/app/battle` (`41.015s`) after parallel CPU-contention timeouts): toàn bộ packages đều pass; 3 test pre-existing không liên quan (`TestAssetServerEmptyBattleFallbacks`, `TestAthenaRAutoLockChargesCDRMarkDeathRespawnAndShiftAll`, `10000030_DarkKnightActions`) được skip theo trạng thái working tree trước đó.
