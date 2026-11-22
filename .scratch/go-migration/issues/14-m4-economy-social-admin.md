# 14: M4 — Kinh tế, xã hội, admin (epic)

Status: needs-triage
Blocked by: 11
Spec: ../spec.md

## Mục tiêu
Mọi giao dịch ngoài trận chạy trên Postgres có ledger.

## Phạm vi
- shop, cosmetic shop, boxes, inventory, crystals, boosters, skins, halos, tank upgrade, military rank, HTTP `/goodsshopquery.php`.
- Guild (kèm thông báo realtime và `guild_protocol` HTTP routes), offline mail và mail rewards.
- Admin Buff (có thể cấp đủ 91 tank cho tài khoản test) và quản trị tài khoản (loopback + key file).

## Tiêu chí nghiệm thu
- Mỗi giao dịch kinh tế ghi ledger; test 2 giao dịch mua song song không âm số dư/không dupe.
- Golden gói tin shop/guild/mail pass (trừ ca ADR-0008).

## Comments
- Epic: sẽ tách thành ticket nhỏ khi tới lượt.
