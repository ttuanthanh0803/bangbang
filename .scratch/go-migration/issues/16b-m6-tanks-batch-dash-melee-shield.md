# 16b: M6 — 81 Tank Batch 2 (Dash / Melee / Shield / Form — 27 Tanks)

Status: done
Blocked by: 12
Parent: 16
Spec: ../spec.md

## Mục tiêu
Port 27 tank thiên về dash, melee, shield và form-switch theo kiến trúc `TankBehavior` + `BaseBehavior` + registered `Deadline`s, đối chiếu Observable State với `tanks_m6_vectors.json`:
- `10000003` Panda
- `10000029` Chopper
- `10000030` DarkKnight
- `10000031` Captain
- `10000034` Hulk
- `10000035` Pegasus
- `10000036` Wukong
- `10000038` Ghost
- `10000040` Wolf
- `10000041` Legolas
- `10000042` Songoku
- `10000043` Giong
- `10000046` Luffy
- `10000049` Transformer
- `10000050` TimeHunter
- `10000051` SonTinh
- `10000053` Superman
- `10000059` Phoenix
- `10000061` Angel
- `10000062` Optimus
- `10000063` ThachSanh
- `10000064` Ichigo
- `10000065` Mermaid
- `10000066` Edwina
- `10000067` ZhaoYun
- `10000070` Deadpool
- `10000075` LuBu

## Tiêu chí nghiệm thu
- Toàn bộ 27 tank đăng ký trong `factory.go::NewBehavior`, pass `ValidateNoUnregisteredTimeFields` và diff test `tanks_m6_vectors.json`.
