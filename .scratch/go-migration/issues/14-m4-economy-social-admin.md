# 14: M4 — Kinh tế, xã hội, admin (epic)

Status: ready-for-agent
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
- Epic đã được tách thành 4 sub-ticket:
  - [14a](14a-m4-economy-ledger-shop-boxes-inventory.md): Postgres economy ledger, Normal Shop (`C60008`), Cosmetic Shop (`C250`/`C153`), Boxes (`fixed`/`random` all-or-nothing), Inventory & HTTP `/goodsshopquery.php` + `/capi/normalshopquery.php`.
  - [14b](14b-m4-progression-upgrades-skins-halos-boosters-crystals-military.md): Nâng cấp tank, Skins, Halos, Boosters, Crystals & Military Rank.
  - [14c](14c-m4-social-guilds-protocol-offline-mail-rewards.md): Guilds (realtime + HTTP `guild_protocol`), Offline Mail & Mail Rewards.
  - [14d](14d-m4-admin-buff-91-tanks-accounts-loopback-diff.md): Admin Buff (cấp đủ 91 tank), quản trị tài khoản loopback + key file & kiểm thử M4 toàn diện.
