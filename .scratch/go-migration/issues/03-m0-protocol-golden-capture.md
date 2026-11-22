# 03: M0 — Golden capture giao thức HTTP/WS và lobby

Status: ready-for-agent
Spec: ../spec.md

## Mục tiêu
Xuất golden fixture cho các tương tác ngoài trận để Go so khớp response.

## Phạm vi
- HTTP `/api/login`, `/api/session`, `/health`; WS handshake và các ca bị chặn (Origin sai, msgID ngoài `ALLOWED_MESSAGES`, payload M3/M4/M8 sai).
- Sixcube AUTH (51/52), GATE Enter (54/56 và patch 1016/1023/1100/1150), Ping (61→1003), CHAT (54/60).
- Response lobby/shop/guild/mail cơ bản (định dạng packet, không so DB).
- Chạy trên bản sao DB; không sửa `server/`.
- Đánh dấu rõ các fixture thuộc hành vi sẽ đổi theo ADR-0008 (login tự tạo tài khoản, tài khoản '1').

## Tiêu chí nghiệm thu
- Fixture xuất lặp lại cho kết quả giống nhau (ngoại trừ field thời gian/token được chuẩn hóa).
- README liệt kê từng fixture và message tương ứng.
- `git diff --stat server/ data/` không có thay đổi.

## Comments
- 2026-11-22: Done. Created `tools/golden_capture/protocol_capture.py` and generated reproducible fixtures in `server-go/testdata/golden/protocol/` (`http_auth_health.json`, `ws_validation.json`, `sixcube_auth_gate_chat.json`, `lobby_shop_guild_mail.json`, `README.md`), explicitly marking ADR-0008 divergences (`login_auto_register`, `login_test_account_1`). Verified byte-identical reproducibility across two fresh DB copies via `--verify-reproducible` and `pytest`.
