# 14d: M4 — Admin Buff (91 Tanks), Account Lifecycle (Loopback + Key File) & Full M4 Diff Suite

Status: ready-for-agent
Blocked by: 14b, 14c
Parent: 14
Spec: ../spec.md

## Mục tiêu
Port công cụ quản trị nội bộ (`admin_buff.py` cấp đủ 91 tank & tài nguyên cho tài khoản test, `admin_accounts.py`, `account_lifecycle.py`) bảo vệ bằng loopback + key file, cùng bộ kiểm thử diff/tích hợp hoàn chỉnh cho toàn Epic 14.

## Phạm vi
- Endpoint/CLI admin loopback-only + xác thực key file theo cấu hình server.
- `AdminBuff` cấp đủ 91 tank test + vật liệu nâng cấp/tiền tệ có ghi `ledger`.
- Quét & đóng toàn bộ tiêu chí nghiệm thu Epic 14.

## Tiêu chí nghiệm thu
- Mọi request admin ngoài loopback hoặc sai key bị từ chối `403`.
- Cấp đủ 91 tank test thành công trên Postgres; `make check` pass (`0 issues`).
