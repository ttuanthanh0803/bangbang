# 13d: M3 — Bot AI (20 Profiles, Teamwork, Elite PRO V3) & Bot/PK Diff Tests

Status: done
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

## Kết quả hoàn thành
- Bổ sung hooks `OnTick`, `OnActorHP`, `OnActorDeath`, `ActiveProjectiles`, `HazardObject` + `RegisterHazard`/`ActiveHazards` trên `internal/domain/arena`.
- Port đầy đủ hệ thống Bot AI modular trong `internal/domain/bots/`: `navigation.go` (A* lưới 24px, max 4500 nodes, fast clear maps), `pro_navigation.go`, `hazards.go` (`388311 -> 120` + 24px safety margin), `obstacles.go`, `engagement.go`, `execution.go` (held-fire PRO V3), `teamwork.go` (phân vai 91 tank, focus scoring, 600ms/1800ms lease), `profiles.go` (20 profile + core fallback phủ 91 tank), `controller.go` (`legacy` & `elite_v1` PRO V3 với `arena.Deadline` compliance hoàn chỉnh).
- Gắn `bots.NewController` & `PKState.RecordHP`/`OnDeath` vào `internal/app/battle` (`manager.go`, `shared.go`) và `internal/app/lobby/rooms_bridge.go`.
- Sinh `testdata/golden/bots_pk_vectors.json` trực tiếp từ Python Oracle và nghiệm thu `TestBotAndPKGoldenDiff`, `TestValidateNoUnregisteredTimeFieldsBots`, `TestController4v4LegacyVsEliteM2`, và `TestSharedMatch4v4BotAIRace` dưới `-race`.
