# 13: M3 — Phòng, matchmaking, ranked, reconnect, bot (epic)

Status: needs-triage
Blocked by: 12
Spec: ../spec.md

## Mục tiêu
Chơi PvP 1v1/4v4 nhiều người và bot.

## Phạm vi
- Rooms, chọn Tank (prebattle selection), matchmaking, ranked ELO, loading barrier.
- Reconnect 120s cho solo và multiplayer (registry theo profileID).
- Bot AI đầy đủ, 20 profile, bot_teamwork/elite/pro, pk_rules.
- HTTP `/api/bots/get|save` giới hạn chỉ cho phòng tập/custom (tuyệt đối không ảnh hưởng Ranked/PvP công khai).

## Tiêu chí nghiệm thu
- Diff test bot/PK theo tầng dung sai; 2 tài khoản vào cùng phòng, ranked cập nhật ELO trong 1 transaction.
- Test ngắt kết nối <120s vào lại tiếp tục trận; >120s xử lý theo quy tắc cũ.

## Comments
- Epic: sẽ tách thành ticket nhỏ khi tới lượt.
