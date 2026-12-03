# 16a: M6 — 81 Tank Batch 1 (Projectile / AOE / Buff / Caster — 27 Tanks)

Status: done
Blocked by: 12
Parent: 16
Spec: ../spec.md

## Mục tiêu
Port 27 tank thiên về projectile, AOE, buff, beam và caster theo kiến trúc `TankBehavior` + `BaseBehavior` + registered `Deadline`s, đối chiếu Observable State với `tanks_m6_vectors.json`:
- `10000032` Teddy
- `10000033` Pea
- `10000037` Hulu
- `10000039` Thor
- `10000045` Sponge
- `10000047` Pikachu
- `10000057` Dracula
- `10000058` Medusa
- `10000069` Scorpion
- `10000071` Joker
- `10000072` Apocalypse
- `10000074` DiaoChan
- `10000076` Kaneki
- `10000084` Zhuge
- `10000086` Fox
- `10000087` Erlang
- `10000089` StarLord
- `10000090` Natsu
- `10000097` Magneto
- `10000098` Simayi
- `10000101` Sniper
- `10000104` Falcon
- `10000105` FireGod
- `10000106` Elsa
- `10000107` Hikari
- `10000111` Tsubasa
- `10000112` ChuDu

## Tiêu chí nghiệm thu
- Toàn bộ 27 tank đăng ký trong `factory.go::NewBehavior`, pass `ValidateNoUnregisteredTimeFields` và diff test `tanks_m6_vectors.json`.
