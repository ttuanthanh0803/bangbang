# BangBang R2 asset Worker

Worker đứng trước game: **Edge Cache → R2 → fallback `netzone.id.vn` (tự lưu ngược vào R2)**.
Mọi request không phải asset (`.js`, `.css`, `.html`, `/html5/ws`, `/api/*`, ...) được chuyển thẳng về origin (Tunnel/VPS).

## Deploy

1. [wrangler.toml](wrangler.toml) đã cấu hình cho `bangbang.ttuanthanh.tech` (zone `ttuanthanh.tech`) và bucket `bangbang-assets`; sửa nếu bạn đổi tên.
2. Đăng nhập và deploy:
   ```bash
   cd infra/r2-asset-worker
   npx wrangler login
   npx wrangler deploy
   ```
3. Đảm bảo hostname `bangbang.ttuanthanh.tech` đã trỏ về origin (Tunnel hoặc DNS proxied) và assets đã `./scripts/sync-assets.sh push` lên bucket.

## Kiểm tra

```bash
curl -I https://bangbang.ttuanthanh.tech/mdlist.xml
```

- Lần đầu: `X-Asset-Source: r2` (hoặc `fallback` nếu R2 chưa có file).
- Lần sau: `CF-Cache-Status: HIT`.

## Tắt fallback

Đặt `ENABLE_UPSTREAM_FALLBACK = "false"` trong `wrangler.toml` rồi `npx wrangler deploy` lại.

## Test

```bash
npm test
```
