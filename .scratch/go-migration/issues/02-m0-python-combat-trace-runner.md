# 02: M0 — Python combat trace runner

Status: ready-for-agent
Blocked by: 01
Spec: ../spec.md

## Mục tiêu
Chạy kịch bản bằng `BattleArena(state, clock=FakeClock, rng=Random(seed))` và xuất Golden Trace.

## Phạm vi
- `tools/golden_capture/` : FakeClock, runner đọc kịch bản (ticket 01), xuất Observable State theo từng sự kiện ra JSON.
- Chạy được trên bản sao DB/gamedata, không ghi vào `data/bangbang.sqlite3`.
- Kịch bản mẫu cho 10 Tank mẫu của M2 (IronMan, Gundam, QuanVu, Panther, Assassin, Pumpkin, ThuyTinh, Aquaman, Noel, Kakashi).
- Không sửa `server/`; nếu cần inject clock/rng mà code chưa hỗ trợ thì ghi vào Comments và hỏi trước.

## Tiêu chí nghiệm thu
- Chạy 2 lần cùng seed cho trace giống hệt nhau (so sánh byte).
- Có ít nhất 1 kịch bản cho mỗi trong 10 Tank mẫu, lưu ở `server-go/testdata/golden/`.
- `git diff --stat server/ data/` không có thay đổi.

## Comments
