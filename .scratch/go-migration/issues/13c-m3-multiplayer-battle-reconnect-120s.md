# 13c: M3 — Multiplayer Battle Coordinator & 120s Reconnect Registry

Status: ready-for-agent
Blocked by: 13b
Parent: 13
Spec: ../spec.md

## Mục tiêu
Chạy trận PvP nhiều người chơi trên shared `Arena` (tối đa 1 trận hoạt động mỗi `profileID`) và hỗ trợ reconnect 120s cho cả solo lẫn multiplayer theo ADR-0004.

## Phạm vi
- Registry `profileID -> active match` in-memory (khóa tối đa 1 trận/profile, không dùng `reserved_runs` SQL).
- Hỗ trợ disconnect tạm thời & timer reconnect **120 giây** cho cả solo và multiplayer:
  - Dưới 120s: gắn lại socket vào `Arena` đang chạy, đẩy snapshot đầy đủ (trạng thái phòng, actor, HP/shield/buff/cooldown/object, scoreboard `pk_rules`) và tiếp tục trận liền mạch.
  - Quá 120s (hoặc thoát chủ động): xử lý forfeit/rời trận theo quy tắc cũ và kết toán transaction nếu kết trận.
- Dây nối `SettleSharedMatch` từ `13a` khi `Arena` kết thúc trận nhiều người chơi.

## Tiêu chí nghiệm thu
- Test ngắt kết nối <120s vào lại tiếp tục trận thành công (cả solo và 2 người chơi).
- Test ngắt kết nối >120s xử lý đúng forfeit/kết toán theo quy tắc cũ.
- `make check` pass với `-race`.
