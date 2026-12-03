# Python BattleService Baseline Benchmark (Ticket 04)

Đo trực tiếp trên `server/app/lobby/multiplayer_battle.py` (`shared-battle` single thread, nhịp 20ms) với các phòng 4v4 thực tế (1 người + 7 Bot AI / phòng trên map 4 `pk_snow`) chạy trên bản sao SQLite tạm.

## Cấu hình môi trường đo
- **Python:** `3.12.14` (x86_64)
- **CPU cores:** `16`
- **Native Acceleration:** `{"requested": "auto", "active": "cpp", "abi_version": 1, "checkpoint": "cpp", "scope": "map rectangle queries, native nine-cell walking, checkpoint graph construction", "checkpoint_source_sha256": "7927eb355b5fd35b743c30f49a9848c9e681b8c6298ccbdd98f4377c0c717935", "checkpoint_binary_sha256": "bc57c8492ae58427d24f28a3eeac50f87b4de55ed9c54d2c005ac9f15cc7861f", "checkpoint_startup_self_test": "passed", "source_sha256": "a43df47fb9867ca8e53a7d5e8f1a2f6eaa2a44df12bc5d8a12d4264386b9c87e", "binary_sha256": "90bb3ff74b0186b8645de5d548654fa475bcbc2df748d017f795d6c25cf18179", "platform": "linux-x86_64", "startup_self_test": "passed"}`
- **Ngân sách mỗi tick (50Hz):** `20.00 ms`

## Bảng kết quả theo số phòng 4v4

| Số phòng 4v4 | Tổng Actors (8/phòng) | p50 Sim (ms) | p95 Sim (ms) | p99 Sim (ms) | p99 Persist (ms) | p50 Total (ms) | p99 Total (ms) | CPU (1 core = 100%) | RAM RSS (MB) |
|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|
| 1 | 8 | 0.04 | 10.15 | 23.51 | 7.55 | 4.00 | 31.06 | 33.4% | 65.9 |
| 2 | 16 | 0.04 | 10.04 | 35.80 | 9.23 | 7.32 | 45.03 | 50.0% | 72.6 |
| 4 | 32 | 0.04 | 20.58 | 79.47 | 24.35 | 10.08 | 103.82 | 68.7% | 82.4 |

## Nhận xét ngưỡng lag (> 20ms)

- **Ngưỡng vượt 20ms (Total = Sim + SQLite Checkpoint):** Bắt đầu từ **1 phòng 4v4** (8 actors) với `p99_total = 31.06 ms` (Sim p99 = `23.51 ms`, SQLite persist p99 = `7.55 ms`).
- **Ngưỡng vượt 20ms thuần Simulation (kể cả khi tắt SQLite checkpoint):** Tại **1 phòng 4v4** (8 actors), riêng tính toán Python trên 1 thread đã đạt `p99_sim = 23.51 ms`.
- **Kết luận đối chiếu với mục tiêu M7 (Go):** Do chạy 1 thread/GIL và `dump_arena` mỗi tick, Python chạm trần 20ms ở quy mô vài chục phòng 4v4. Bản Go dùng Actor per-Arena đa nhân + bỏ checkpoint giữa trận nhắm tới **~250 phòng 4v4 (2,000 CCU) với p99 tick < 5ms**.
