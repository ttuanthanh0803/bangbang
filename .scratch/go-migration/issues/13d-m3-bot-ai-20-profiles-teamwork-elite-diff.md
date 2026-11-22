# 13d: M3 — Bot AI (20 Profiles, Teamwork, Elite PRO V3) & Bot/PK Diff Tests

Status: ready-for-agent
Blocked by: 13c
Parent: 13
Spec: ../spec.md

## Mục tiêu
Port hệ thống Bot AI đầy đủ (`bot_ai.py`, `bot_ai01`–`bot_ai20`, `bot_teamwork.py`, `bot_elite.py`, `bot_pro_navigation.py`, `bot_pro_hazards.py`, `bot_engagement.py`, `bot_execution.py`, `bot_obstacles.py`) và kiểm chứng parity theo tầng dung sai với Python Oracle.

## Phạm vi
- Package `internal/domain/bots` mở rộng thêm AI controller (`legacy` + `elite_v1` PRO V3), định tuyến di chuyển né tường/vật cản/hazards, phối hợp mục tiêu (`bot_teamwork`), kích hoạt skill/execute/engagement và 20 behavior profile (`bot_ai01`–`bot_ai20`).
- Gắn controller vào slot AI trong `Arena` khi phòng có bot (solo, custom, casual, ranked).
- Bộ golden diff test cho Bot + PK (`pk_rules`) theo tầng dung sai Spec §4 và test 4v4 PvP/Bot end-to-end.

## Tiêu chí nghiệm thu
- Diff test Bot/PK pass theo tầng dung sai quy định tại Spec §4.
- Test trận 4v4 bot hoàn chỉnh chạy ổn định dưới `-race` không panic/deadlock.
- `make check` pass (`0 issues`).
