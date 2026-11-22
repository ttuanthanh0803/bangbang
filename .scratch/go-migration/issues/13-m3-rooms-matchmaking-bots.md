# 13: M3 — Phòng, matchmaking, ranked, reconnect, bot (epic)

Status: ready-for-agent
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
- Epic đã được tách thành 4 sub-ticket:
  - [13a](13a-m3-pk-rules-ranked-elo-bots-api.md): PK scoring/settlement (`pk_rules`), Ranked ELO + shared multi-human Postgres transaction commit, và `/api/bots/get|save` giới hạn phòng tập/custom (ADR-0008).
  - [13b](13b-m3-rooms-prebattle-matchmaking-barrier.md): Rooms, chọn tank prebattle, matchmaking casual/ranked, loading barrier.
  - [13c](13c-m3-multiplayer-battle-reconnect-120s.md): Multiplayer coordinator, registry `profileID -> match`, reconnect 120s cho solo & multiplayer.
  - [13d](13d-m3-bot-ai-20-profiles-teamwork-elite-diff.md): Bot AI đầy đủ (20 profile, teamwork, elite PRO V3, hazards/navigation) & Bot/PK diff tests.
