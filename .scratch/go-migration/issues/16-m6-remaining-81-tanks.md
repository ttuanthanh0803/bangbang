# 16: M6 — 81 Tank còn lại (epic)

Status: needs-triage
Blocked by: 12
Spec: ../spec.md

## Mục tiêu
Port toàn bộ 81 Tank playable còn lại, chia batch.

## Phạm vi
- Danh sách 91 tank playable lấy từ `registry.py` (`93` file `*_actions.py` trừ `economy_actions.py` và `robo_actions.py`), bỏ 10 tank mẫu M2 còn **81 tank**, chia batch theo độ phức tạp (projectile/AOE/buff → dash/melee/shield/form → summon/clone/zone/control).
- Mỗi batch một ticket; mỗi Tank có Golden Trace, file Go, đăng ký registry.

## Tiêu chí nghiệm thu
- 91/91 Tank playable đăng ký và pass diff test theo tầng.
- Tank tuân thủ Deadline convention (test phản chiếu) và kiến trúc `TankBehavior`/Capabilities (`spec.md` §5b).

## Comments
- Epic: sẽ tách thành ticket nhỏ khi tới lượt.
