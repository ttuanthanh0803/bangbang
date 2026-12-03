---
status: accepted
---
# Gamedata đọc trực tiếp từ XML và static bundle (không dính SQLite)

Python import 98 file XML (20MB) vào bảng SQLite `client_*` (mọi cột TEXT), đồng thời lưu nhiều dữ liệu tĩnh gameplay trong bảng `settings` (71 `battle_map_*`, `map101_walls`, `cosmetic_shop_catalog`, `skin_effect_maps`, `garage_trailer`, `character_seed_v1`, `quanvu_hint_client`), `lobby_frames` và `http_bootstrap`. Go đọc thẳng `data/xmlpack/*.xml` cùng bộ static JSON/binary đã export 1 lần vào `data/gamedata/` (kèm `starter_profile.json` và `manifest.sha256` kiểm toàn vẹn) vào RAM bất biến lúc boot, giữ luật last-row-wins theo thứ tự dòng cho `SkillTemplate_table.xml` và `BulletExhibit_table.xml` cùng merge World Boss. Postgres chỉ chứa dữ liệu người chơi/runtime; Go và test combat không phụ thuộc SQLite.

## Considered Options
- **Import vào Postgres:** thêm bước đồng bộ với XML, 98 bảng TEXT, test combat phải dựng DB. Loại.
- **`go:embed`:** deploy 1 file nhưng +20MB và đổi balance phải build lại; có thể bổ sung sau vì dùng chung parser.
