# 13b: M3 — Rooms, Prebattle Selection, Matchmaking & Loading Barrier

Status: ready-for-agent
Blocked by: 13a
Parent: 13
Spec: ../spec.md

## Mục tiêu
Port vòng đời phòng chờ, chọn tank trước trận (`prebattle_selection.py`), ghép trận thường/Ranked, và đồng bộ loading barrier giữa nhiều tài khoản trước khi vào `Arena`.

## Phạm vi
- Room state machine trong `internal/app/rooms` (tạo phòng, vào/ra phòng, sẵn sàng, đổi phe, roster bot dùng `bots.EffectiveRoomSetup` theo scope phòng).
- Prebattle tank selection (`prebattle_selection`) & loading barrier timeout/all-ready trước khi khởi tạo trận.
- Hàng đợi matchmaking casual và Ranked (bao gồm giữ bất biến ELO-based PRO V3 cho Ranked).
- Codec Sixcube cho gói phòng & prebattle/matchmaking trong `internal/protocol` / `internal/app/rooms`.

## Tiêu chí nghiệm thu
- Test 2 tài khoản thật qua WS cùng vào một phòng, chọn tank, qua loading barrier và bắt đầu trận đồng thời.
- `make check` pass.
