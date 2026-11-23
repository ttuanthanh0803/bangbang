# 15b: M5 — PvE Chapters 1–9, NPC/Boss, Stamina, Progress & Scoring

Status: done
Parent: 15-m5-map-modes-pve-worldboss.md
Spec: ../spec.md

## Scope
- `server-go/internal/domain/modes/pve.go`:
  - PvE Chapters 1–9 catalog (49 normal maps, 44 hard aliases, `CITIES`, `NAMES`, `ResolvePvERequest`).
  - Stamina/ticket rules (`pve_stamina.py`: 1 Xu = 100 thew, max 32767).
  - Progress & city unlock rules (`pve_progress.py`: sequential chapter unlocks, normal-before-hard, `CityRecordPacket`, `CityBodyPacket`).
  - Scoring & grading (`pve_scoring.py` & `pve_rules.py`: M29 `m29_helper_weighted_v1` and legacy grading).
  - Chapter 1–9 waves, bosses, hazards, and `PvENpcBehavior` using `arena.TankBehavior` / `arena.RoboBehavior` & `arena.Deadline`.
- Golden diff tests & `arena.ValidateNoUnregisteredTimeFields` in `m5_diff_test.go`.
