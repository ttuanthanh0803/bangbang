# 04: Semaphore chống OOM Argon2id khi Login Burst & Nâng DB Pool (`DBMaxConns = 80`)

Status: resolved
Blocked by: none
Spec: ../spec.md

## Mục tiêu

Ngăn chặn tình trạng Linux OOM Killer giết server khi hàng trăm người chơi đăng nhập/đăng ký đồng thời (do Argon2id cấp phát 64 MiB RAM mỗi lượt), đồng thời nâng giới hạn pool PostgreSQL mặc định phù hợp với tải 2.000 CCU.

## Phạm vi chi tiết

1. **Cấu hình giới hạn đồng thời hash (`internal/config/config.go`, `internal/app/auth/`)**:
   - Thêm `AuthHashConcurrency int` (`--auth-hash-concurrency`, `BB_AUTH_HASH_CONCURRENCY`, mặc định `0` $\rightarrow$ tự gán `runtime.NumCPU()`, tối thiểu `1`; ví dụ trên 8 vCPU = tối đa 8 luồng Argon2id song song $\approx 512\text{ MiB}$ RAM đỉnh).
   - Thêm `AuthHashWaitTimeout time.Duration` vào `auth.Config` (mặc định `3 * time.Second`).
2. **Semaphore bảo vệ Argon2id (`internal/app/auth/service.go`)**:
   - Tạo `hashSem chan struct{}` bên trong `auth.Service` khởi tạo theo `cfg.HashConcurrency`.
   - Thêm helper `acquireHashSlot(ctx context.Context) (func(), error)` dùng `select` với `ctx.Done()` và `time.NewTimer(s.cfg.HashWaitTimeout)`.
   - Áp dụng `acquireHashSlot` trước khi chạy:
     - `s.cfg.Hasher.Hash(password)` trong `Register`
     - `VerifyPassword(password, user.PasswordHash)` trong `Login`
     - `s.cfg.Hasher.Hash(newPassword)` trong `ResetPassword`
   - Đảm bảo `release()` luôn được gọi trong `defer` (hoặc gọi ngay sau bước hash, **trước khi** mở Postgres transaction để không giữ semaphore trong lúc chờ I/O DB).
   - Nếu quá tải timeout chờ slot hash (tránh treo goroutine HTTP và tránh trả 500 giả): `Register`/`Login` trả `Result{StatusCode: http.StatusServiceUnavailable, Body: ResponseBody{Success: false, Message: "Máy chủ đang bận xử lý đăng nhập. Vui lòng thử lại sau."}}`.
3. **Nâng DB Pool mặc định (`internal/config/config.go`, `internal/store/postgres/db.go`)**:
   - Cập nhật `Defaults().DBMaxConns` và `DefaultPoolConfig().MaxConns` từ `25` lên `80`.
   - Đảm bảo CLI flag `--db-max-conns` và env `BB_DB_MAX_CONNS` vẫn override được như cũ.

## Các file dự kiến chạm tới

- `server-go/internal/config/config.go`
- `server-go/internal/bootstrap/bootstrap.go`
- `server-go/internal/app/auth/service.go` (và `service_test.go`)
- `server-go/internal/store/postgres/db.go`

## Tiêu chí nghiệm thu

- Unit test cho `auth.Service`:
  - Khi cấu hình `HashConcurrency = 2` và giữ semaphore bận hoặc gửi burst đồng thời vượt giới hạn + timeout ngắn (ví dụ `50ms`), các request quá tải trả về `503 Service Unavailable` sạch sẽ thay vì cấp phát tràn RAM; số lượng hash chạy đồng thời không bao giờ vượt `HashConcurrency`.
  - `Defaults().DBMaxConns == 80` và `DefaultPoolConfig().MaxConns == 80`.
- Chạy `cd server-go && go test -race ./internal/app/auth/... ./internal/config/... ./internal/store/postgres/...` pass 100%.

## Comments

- Đã thêm `AuthHashConcurrency` (`--auth-hash-concurrency`, `BB_AUTH_HASH_CONCURRENCY`, default `runtime.NumCPU()`), `HashWaitTimeout` (`3s`), và semaphore `hashSem` bảo vệ Argon2id trong `Register`, `Login`, `ResetPassword` (giải phóng ngay trước khi mở DB tx, trả `503 Service Unavailable` khi quá tải timeout).
- Đã nâng mặc định `Defaults().DBMaxConns` và `DefaultPoolConfig().MaxConns` từ `25` lên `80`.
- Đã chạy `go test -race ./internal/app/auth/... ./internal/config/... ./internal/store/postgres/... ./internal/bootstrap/...` (gồm `TestAuthHashSemaphoreBoundsConcurrencyAndReturns503OnTimeout`) pass 100%.
