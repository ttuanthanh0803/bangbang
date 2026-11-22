# 15: M5 — Map mode, PvE ch1–9, World Boss (epic)

Status: needs-triage
Blocked by: 13
Spec: ../spec.md

## Mục tiêu
Hoàn thiện mọi chế độ chơi.

## Phạm vi
- Map mode: death, escort, occupy, base, maya, quicksand, lightning, fastfood, cow, totem, portals; hoàn thiện NPC/map actor (`robo_actions.py` / `MayaChieftain`).
- PvE chapter 1–9, NPC, boss, stamina, progress, scoring.
- World Boss round toàn cục và cơ chế ADR-0004: vào trận chỉ kiểm tra đủ stamina/vé + giữ khóa in-memory tối đa 1 trận/profile; trừ stamina/vé + cộng thưởng nguyên tử trong 1 transaction khi kết trận/rời trận (server sập → chưa trừ DB = tự động hoàn 100%).

## Tiêu chí nghiệm thu
- Diff test theo tầng cho từng mode, từng chapter; World Boss round lifecycle có test.
- Server sập giữa PvE/World Boss: stamina/vé chưa bị trừ DB (tự động hoàn 100%) và người chơi mở được trận mới sau khi restart.

## Comments
- Epic: sẽ tách thành ticket nhỏ khi tới lượt.
