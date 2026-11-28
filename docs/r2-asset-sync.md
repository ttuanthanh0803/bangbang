# Quy trình cập nhật Asset & Đồng bộ lên Cloudflare R2

Ghi chú các bước cần làm mỗi khi sửa đổi asset tĩnh (bản dịch `.mo`, `*_catalog.json`, SWF, ảnh, v.v.) trong `www/`.

---

## 1. Nếu sửa bản dịch tiếng Việt (Giáo quan / UI / Item)

1. Cập nhật các cặp `"chuỗi tiếng Trung": "bản dịch tiếng Việt"` vào mục `"translations"` trong `www/html5/m81331_locale_catalog.json`.
   - Với các bảng trong `m8_garage_catalog.json` (items/skills/tanks), có thể dùng `tools/update_garage_locale.py`.
2. Đồng bộ từ `m81331_locale_catalog.json` sang file `.mo` của Flash (`www/rez/vi_VN/mo/data_b.mo`):
   ```bash
   python3 tools/sync_m81331_to_flash_mo.py --dry-run
   python3 tools/sync_m81331_to_flash_mo.py
   ```

> **Lưu ý:** Không sửa trực tiếp text tiếng Trung trong các file XML ở `data/xmlpack/`, vì Flash client tra cứu bản dịch theo key là chuỗi tiếng Trung gốc.

---

## 2. Đẩy asset mới lên Cloudflare R2

Bộ lọc `scripts/r2-assets.filter` đã bao gồm sẵn `/rez/**`, `/assets/**`, `/html5/assets/**`, `/html5/assets_*/**`, `/html5/*_catalog.json`, `/*.dat`, `/*.swf`, `/*.swz`, `/mdlist.xml`.

```bash
# Kiểm tra danh sách file sẽ được upload
./scripts/sync-assets.sh push --dry-run

# Đẩy các file thay đổi lên R2
./scripts/sync-assets.sh push

# Kiểm tra trạng thái & probe R2_PUBLIC_URL/mdlist.xml
./scripts/sync-assets.sh verify
```

---

## 3. Xóa Cache để người chơi nhận bản mới

### A. Purge Cache trên Cloudflare (nếu dùng Custom Domain / Cache Rule)
Mỗi khi **sửa đè file cũ** (ví dụ `data_b.mo`, `m81331_locale_catalog.json`, `mdlist.xml`):
1. Vào **Cloudflare Dashboard** → chọn domain (`ttuanthanh.tech`).
2. Vào **Caching → Configuration → Custom Purge**.
3. Chọn **URL** và dán các đường dẫn đầy đủ cần làm mới (mỗi dòng 1 URL), ví dụ:
   - Nếu asset qua Custom Domain R2:
     ```text
     https://assets.ttuanthanh.tech/rez/vi_VN/mo/data_b.mo
     https://assets.ttuanthanh.tech/html5/m81331_locale_catalog.json
     ```
   - Nếu asset đi qua domain chính (Cloudflare Tunnel có bật Cache Rule):
     ```text
     https://bangbang.ttuanthanh.tech/rez/vi_VN/mo/data_b.mo
     https://bangbang.ttuanthanh.tech/html5/m81331_locale_catalog.json
     ```
4. Bấm **Purge**.

*(Nếu dùng trực tiếp link `https://pub-*.r2.dev` thì không có Cloudflare CDN cache, có thể bỏ qua bước Purge này).*

### B. Cache phía trình duyệt / Flash
- Nhấn `Ctrl+Shift+R` hoặc mở tab ẩn danh / xóa cache trình duyệt rồi vào lại game.

---

## 4. Ghi chú thiết lập Custom Domain cho R2 (nếu cần)

1. **Cloudflare Dashboard → R2 Object Storage → `bangbang-assets` → Settings → Public Access → Custom Domains → Connect Domain** (ví dụ `assets.ttuanthanh.tech`).
2. **CORS Policy** trong tab **Settings** của bucket `bangbang-assets`:
   ```json
   [
     {
       "AllowedOrigins": [
         "https://bangbang.ttuanthanh.tech"
       ],
       "AllowedMethods": [
         "GET",
         "HEAD"
       ],
       "AllowedHeaders": [
         "*"
       ],
       "MaxAgeSeconds": 86400
     }
   ]
   ```
3. Cập nhật `R2_PUBLIC_URL=https://assets.ttuanthanh.tech` trong `.env.r2` rồi chạy `./scripts/sync-assets.sh verify`.
