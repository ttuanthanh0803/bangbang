# 16c: M6 — 81 Tank Batch 3 (Summon / Zone / Control — 27 Tanks)

Status: done
Blocked by: 12
Parent: 16
Spec: ../spec.md

## Mục tiêu
Port 27 tank thiên về summon, zone, trap và control theo kiến trúc `TankBehavior` + `BaseBehavior` + registered `Deadline`s, đối chiếu Observable State với `tanks_m6_vectors.json`:
- `10000002` Groot
- `10000008` Spider
- `10000044` Naruto
- `10000060` Minion
- `10000073` Baymax
- `10000077` Zoro
- `10000078` Mikasa
- `10000080` Doraemon
- `10000081` SwordGod
- `10000082` Nezha
- `10000083` Strange
- `10000085` Athena
- `10000088` Gilgamesh
- `10000091` CaoCao
- `10000092` Hades
- `10000093` Sasuke
- `10000094` LacLongQuan
- `10000095` Kurumi
- `10000096` Kirito
- `10000099` Mulan
- `10000102` Saitama
- `10000103` Ox
- `10000108` Shadowblade
- `10000109` StoneGod
- `10000113` TimeGoddess
- `10000114` NightWing
- `10000115` Daredevil

## Tiêu chí nghiệm thu
- Toàn bộ 27 tank đăng ký trong `factory.go::NewBehavior`, pass `ValidateNoUnregisteredTimeFields` và diff test `tanks_m6_vectors.json`.
