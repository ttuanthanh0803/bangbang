# 12: M2 — Lõi combat và 10 Tank mẫu (epic)

Status: needs-triage
Blocked by: 02, 05, 11
Spec: ../spec.md

## Mục tiêu
Lõi chiến đấu Go chạy được trận solo.

## Phạm vi
- `geometry` (port `geometry.cpp`, `battle_map.py`, `combat_geometry.py`), `combatmath`, `arena` (1 goroutine, event heap, ticker 20ms, `Deadline` đăng ký, `ShiftAll`), `TankActor`/`TankBehavior` + `BaseBehavior`, capability interfaces (theo `spec.md` §5b).
- 10 Tank mẫu: IronMan, Gundam, QuanVu, Panther, Assassin, Pumpkin(+Hulu), ThuyTinh, Aquaman, Noel, Kakashi (cùng NPC/map actor nền từ `robo_actions.py` nếu map sử dụng).
- Vào trận solo, commit kết trận idempotent theo `match_id` (ADR-0004).
- Danh sách 91 tank playable sinh tự động từ `registry.py`.

## Tiêu chí nghiệm thu
- Diff test 1v1 theo kịch bản (không bot) khớp Observable State theo tầng cho 10 Tank.
- `combatmath` bit-exact với vector Python (`cockroachdb/apd` `prec=60`, tái sử dụng scratch context per-Arena); benchmark đạt ngân sách hiệu năng cho phép 250 phòng chạy ở p99 tick < 5ms.
- Test phản chiếu phát hiện field thời gian không đăng ký.
- `go test -race` với 20 arena đồng thời pass.

## Comments
- Epic: sẽ tách thành ticket nhỏ khi tới lượt.
