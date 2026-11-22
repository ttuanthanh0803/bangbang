# 12d: M2 — 10 Tank Mẫu Batch 2 (Pumpkin, ThuyTinh, Aquaman, Noel, Kakashi) & Arena Benchmark

Status: ready-for-agent
Blocked by: 12c
Parent: 12
Spec: ../spec.md

## Mục tiêu
Port 5 tank mẫu còn lại (phủ đầy đủ các capability: Summon/HuluTurret, WaterWall, ProjectileAbsorb/BorrowedKits, CC/Stasis) và benchmark 250 phòng 4v4:
- `10000052` Pumpkin (+ PumpkinGhost / HuluTurret summon)
- `10000079` ThuyTinh (WaterWallProvider)
- `10000110` Aquaman
- `10000054` Noel
- `10000055` Kakashi (BorrowedKitHost)

## Tiêu chí nghiệm thu
- Diff test pass toàn bộ 13 golden combat traces M0 (`sample_1v1_*` + 10 tank mẫu).
- Reflection test pass toàn bộ 10 tank.
- Benchmark 250 arena chạy song song đạt **p99 tick < 5ms** và chứng minh headroom cho mục tiêu 2,000 CCU.
- `make check` pass.
