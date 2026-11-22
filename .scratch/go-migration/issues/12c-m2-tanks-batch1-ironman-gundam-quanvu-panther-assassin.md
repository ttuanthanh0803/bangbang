# 12c: M2 — 10 Tank Mẫu Batch 1 (IronMan, Gundam, QuanVu, Panther, Assassin)

Status: ready-for-agent
Blocked by: 12b
Parent: 12
Spec: ../spec.md

## Mục tiêu
Port 5 tank mẫu đầu tiên theo kiến trúc `TankBehavior` + `BaseBehavior` + registered `Deadline`s và đối chiếu Observable State bit-exact/tier parity với golden traces từ M0:
- `10000001` IronMan
- `10000019` Gundam
- `10000056` QuanVu
- `10000100` Panther
- `10000048` Assassin

## Tiêu chí nghiệm thu
- Diff test so sánh `ironman_10000001.trace.json`, `gundam_10000019.trace.json`, `quanvu_10000056.trace.json`, `panther_10000100.trace.json`, `assassin_10000048.trace.json` pass đúng parity contract (§4).
- Reflection test `ValidateNoUnregisteredTimeFields` pass cho toàn bộ 5 tank state struct.
- `make check` pass.
