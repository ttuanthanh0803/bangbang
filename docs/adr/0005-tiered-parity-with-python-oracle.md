---
status: accepted
---
# Parity phân tầng với Python Oracle

Khớp bit-exact toàn bộ (kể cả MT19937, libm, thứ tự dict) cho 91 tank playable là quá tốn kém và không cần vì Python sẽ bị thay hẳn. Chọn: bit-exact cho `combat_math` và giá trị sát thương/HP/shield/cooldown (decimal `prec=60`, `ROUND_HALF_UP`, cùng `pycompat` cho round half-even/floordiv/mod); vị trí/geometry/bot AI tương đương trong ±1px; diff test so Observable State chứ không so hex packet. Port trung thành luật/balance/bug đã biết; bug phát hiện ghi issue riêng và sửa sau khi pass diff test.

## Considered Options
- **Bit-exact 100%:** đắt nhất, chậm nhất. Loại.
- **Không oracle, test tay:** không phân biệt được lỗi port với khác biệt có chủ đích. Loại.
- **Số nguyên 128-bit thay decimal:** không thể tái tạo kết quả `prec=60` có phép chia. Loại.

## Consequences
Cần `internal/pycompat`, clock/RNG inject được, và harness Python ở M0 (repo chưa có test nào).
