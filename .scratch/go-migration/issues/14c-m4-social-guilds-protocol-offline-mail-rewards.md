# 14c: M4 — Guilds (Realtime + HTTP), Offline Mail & Mail Rewards

Status: ready-for-agent
Blocked by: 14a
Parent: 14
Spec: ../spec.md

## Mục tiêu
Port hệ thống Quân đoàn (`guilds.py`, `guild_protocol.py` + thông báo realtime CHAT/GATE), Hòm thư offline & Nhận thưởng thư (`offline_mail.py`, `mail_rewards.py`) sang Postgres + Go.

## Phạm vi
- Bảng Postgres `guilds`, `guild_members`, `guild_requests`, `mails`, `mail_claims`.
- HTTP routes `guild_protocol` (`cleaguelist.php`, ...), Sixcube guild opcodes & broadcast online CHAT.
- Offline mail listing, mở thư nhận thưởng nguyên tử (ghi `ledger` + `inventory_items` + `garage_tanks`, all-or-nothing theo sức chứa túi).

## Tiêu chí nghiệm thu
- Gửi/nhận thư thưởng không dupe khi bấm song song; đầy túi hoàn tác an toàn.
- Guild realtime broadcast hoạt động với 2 phiên WS thật; `make check` pass (`0 issues`).
