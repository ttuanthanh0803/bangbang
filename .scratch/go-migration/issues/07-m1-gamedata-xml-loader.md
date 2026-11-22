# 07: M1 — Gamedata XML loader

Status: done
Blocked by: 06
Spec: ../spec.md

## Mục tiêu
Nạp 98 file `data/xmlpack/*.xml` cùng bộ static data export từ SQLite vào `Catalog` bất biến trong RAM (ADR-0006), đảm bảo Go không phụ thuộc SQLite.

## Phạm vi
- Parser XML, kiểm sha256 (so với `template_sources` hoặc `manifest.sha256` riêng).
- Luật last-row-wins theo thứ tự dòng cho `SkillTemplate_table.xml` và `BulletExhibit_table.xml`; merge World Boss (port `world_boss_data.py`).
- Script export một lần ra `data/gamedata/` (kèm `manifest.sha256`): `lobby_frames`, `http_bootstrap`, và toàn bộ static settings ngoài `xmlpack/` (71 `battle_map_*`, `map101_walls`, `cosmetic_shop_catalog`, `skin_effect_maps`, `garage_trailer`, `character_seed_v1`, `quanvu_hint_client`).
- Định nghĩa & nạp `data/gamedata/starter_profile.json` (gói tân thủ public theo ADR-0002).
- Không phụ thuộc Postgres hay SQLite ở runtime/test Go.

## Tiêu chí nghiệm thu
- Test so số dòng từng bảng với `row_count` trong `template_sources` của bản sao DB.
- Test verify đủ 71 map, static catalogs, `lobby_frames`, `http_bootstrap`, `starter_profile.json` khớp `manifest.sha256`.
- Test last-row-wins có ca cụ thể.
- Thời gian boot ghi lại trong Comments.

## Comments
- Cần cài Go 1.24+ (và Docker nếu ticket dùng Postgres) trước khi giao cho agent; hiện chưa có `go` trong môi trường.
- 2026-11-22: Đã export `data/gamedata/` (181 file kèm `manifest.sha256`, `starter_profile.json`, `xml_expected_counts.json`) qua `server-go/scripts/export_gamedata.py` và triển khai `server-go/internal/gamedata`. Toàn bộ 98 bảng XML, 71 `battle_map_*`, static catalogs, 54 `lobby_frames`, 28 `http_bootstrap`, luật last-row-wins (`SkillTemplate_table.xml`, `BulletExhibit_table.xml`) và merge World Boss đều pass `go test -race`.
- Thời gian boot gamedata đo được: ~610ms trong `TestLoadRealCatalog` (`610.030067ms`) và ~620ms khi chạy binary thực tế (`619.528175ms`).
