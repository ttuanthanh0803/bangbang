# 14a: M4 — Postgres Economy Ledger, Normal Shop, Cosmetic Shop, Boxes, Inventory & HTTP Shop Routes

Status: done
Blocked by: 11
Parent: 14
Spec: ../spec.md

## Mục tiêu
Port hệ thống kinh tế cốt lõi từ `normal_shop.py`, `cosmetic_shop.py`, `shop_boxes.py`, `inventory.py`, `economy_actions.py` và HTTP `/goodsshopquery.php` + `/capi/normalshopquery.php` sang Go + Postgres với giao dịch nguyên tử, sổ cái bất biến (`ledger`) và idempotent `shop_receipts`.

## Phạm vi
- Migration `00005_economy_receipts.sql` & các query `sqlc` khóa dòng `profiles FOR UPDATE`.
- `internal/gamedata`: nạp `normal_shop_catalog.json`.
- `internal/protocol/economy.go`: codec cho `C153`, `C250`, `C60008`, `S1039`, `S1023`, `S85`, `S60009`.
- `internal/app/economy/`: `ApplyCurrencyDeltaTx`, Cosmetic Shop (`C250`/`C153`), Normal Shop & Boxes (`C60008` `preview`/`apply`/`status` HMAC proof).
- Nối vào `httpserver` (`/capi/normalshopquery.php`) và `lobby` (`C153`/`C250`/`C60008`).

## Tiêu chí nghiệm thu
- Mọi giao dịch đều ghi `ledger`; 2+ goroutine mua song song không làm số dư âm hoặc nhân đôi vật phẩm/tank.
- Golden diff test `S1039`/`S1023`/`S85`/`S1100`, XML `/goodsshopquery.php`, JSON `/capi/normalshopquery.php` pass.
- `make check` pass (`0 issues`).
