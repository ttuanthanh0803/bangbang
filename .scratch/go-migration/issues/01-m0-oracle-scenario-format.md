# 01: M0 — Định dạng kịch bản Oracle và Observable State

Status: ready-for-agent
Spec: ../spec.md

## Mục tiêu
Định nghĩa hợp đồng dữ liệu để Python Oracle và Go chạy cùng một kịch bản và so cùng một Observable State.

## Phạm vi
- Schema JSON cho kịch bản: map, danh sách Tank (id/level/vị trí), chuỗi input theo mốc ms, seed RNG, giá trị RNG cố định khi cần.
- Định nghĩa Observable State: HP, shield, vị trí, buff, cooldown, chuỗi sự kiện theo thời gian; kiểu số (chuỗi decimal cho giá trị bit-exact, số nguyên pixel cho vị trí).
- Quy tắc so sánh theo tầng: bit-exact cho sát thương/HP/shield/cooldown, ±1px cho vị trí.
- Viết tài liệu `tools/golden_capture/README.md` và JSON Schema; không sửa `server/`.

## Tiêu chí nghiệm thu
- Có JSON Schema validate được 3 kịch bản mẫu (vd 1v1 đánh thường, 1 kỹ năng, 1 buff).
- README mô tả rõ từng field và quy tắc so sánh theo tầng.
- `git diff --stat server/` không có thay đổi.

## Comments
- 2026-11-22: Done. Created `tools/golden_capture/scenario.schema.json`, `observable_state.schema.json`, `validator.py`, `README.md`, and 3 sample scenarios (`sample_1v1_basic.json`, `sample_1v1_skill.json`, `sample_1v1_buff.json`). Verified by `pytest -v tools/golden_capture/test_m0.py` (`14 passed`). `server/` untouched.
