# 15c: M5 — World Boss Round Lifecycle & ADR-0004 Atomic Entry/Settlement

Status: done
Parent: 15-m5-map-modes-pve-worldboss.md
Spec: ../spec.md

## Scope
- `server-go/migrations/00008_pve_worldboss.sql` (`pve_progress`, `pve_stamina`, `world_boss_rounds`, `world_boss_contributions`) + `sqlc` queries.
- `server-go/internal/domain/modes/world_boss.go`: global World Boss round lifecycle (30m active / 60s intermission, 10M HP in thousandths), damage contribution ranking, energy/beam mechanics.
- `server-go/internal/app/battle/pve_worldboss.go`: ADR-0004 read-only entry check + in-memory 1-match/profile lock + atomic 1-transaction settlement on finish/leave (debit stamina/ticket + credit rewards + `ledger` + `pve_progress`/`world_boss_contributions`, idempotent by `match_id`).
- Postgres tests in `pve_worldboss_test.go` proving crash/abort leaves DB stamina untouched (100% auto-refund) and releases profile lock cleanly.
