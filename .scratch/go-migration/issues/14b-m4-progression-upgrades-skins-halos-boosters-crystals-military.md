# 14b: M4 — Tank Upgrade, Skins, Halos, Boosters, Crystals & Military Rank

Status: ready-for-agent
Blocked by: 14a
Parent: 14
Spec: ../spec.md

## Mục tiêu
Port hệ thống nâng cấp & trang bị ngoài trận (`tank_upgrade.py`, `tank_skins.py`, `tank_halos.py`, `boosters.py`, `crystals.py`, `military_rank.py`, `skin_catalog_*`) sang Postgres + Go (`internal/app/economy`, `internal/app/lobby`).

## Phạm vi
- Nâng cấp cấp tank / cường hóa (`stth_level`, tiêu hao nguyên liệu & Bạc/Xu qua `ledger`).
- Trang bị Skin, Halo (`skin_frame_type`, `halo_id`), Booster tấn công/giáp, Crystal schemes.
- Thăng Quân hàm (`military_rank`) & đồng bộ gói tin Garage/Inventory/Profile (`S1150`, `S1100`, `S85`).

## Tiêu chí nghiệm thu
- Diff/golden gói tin nâng cấp, skin/halo, booster, crystal, military rank khớp Python.
- `make check` pass (`0 issues`).
