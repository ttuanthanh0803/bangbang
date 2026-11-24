# Parity review: `tank_daredevil` (`10000115`)

- **Python Oracle:** `server/domain/actions/daredevil_actions.py` (`DaredevilActions`)
- **Go Implementation:** `server-go/internal/domain/tanks/daredevil.go` (`DaredevilBehavior`)
- **Dedicated E2E Parity Tests:** `server-go/internal/domain/tanks/daredevil_parity_test.go`
- **Guideline:** `docs/agents/parity-bug-hunting.md`
- **Date:** 2026-11-24
- **Status:** verified

## Findings

| # | Severity | Area | Python behaviour | Go behaviour | Fix |
|---|---|---|---|---|---|
| 1 | HIGH | `Init` dead method | `nextCharges` and `passiveReadyAt` registered with clock | `Init` was never called by `Arena`, leaving deadlines unregistered | Moved `a.RegisterDeadline(...)` into `OnSpawn` (`daredevil.go:116`) |
| 2 | HIGH | `HandlesSlot0Cast` & `IsReady` | Rejected slot-0 casts return `[]`; `ready`/`dash` block actions | Missing `HandlesSlot0Cast()` and `IsReady()` | Added `HandlesSlot0Cast() bool` and `IsReady() bool` (`daredevil.go:49-52`) |
| 3 | HIGH | `CooldownPacket`, `syncChargeSlots` & CDR | `S1572` carries dynamic slot-0 skill & charge counts; `skill_cooldown(dur)` for charges | Missing `CooldownPacket` & `syncChargeSlots`; `skillCooldown(a, dur)` missed actor CDR; duplicate `emitCD` | Implemented `CooldownPacket`, `syncChargeSlots`, `self.SkillCooldown(a, dur, -1)`, and `a.ActiveCaster != self` guard |
| 4 | HIGH | `dare_space` stealth filter | `enemies(self, area=True)` hits stealthed targets | `areaEnemyTargets` skipped stealthed enemies | Iterated `ar.ActorsInOrder()` live for `391301` (`daredevil.go:678`) |

## Function map

| Python (`DaredevilActions`) | Go (`DaredevilBehavior`) | Status | Notes |
|---|---|---|---|
| `SLOTS`, `CHARGES`, `__init__` | `daredevilSlots`, `NewDaredevilBehavior`, `HandlesSlot0Cast`, `IsReady` | `match` | Initializes `[2, 3, 2]` charges and lifecycle hooks |
| `on_spawn`, `_cooldown`, `update` | `OnSpawn`, `CooldownPacket`, `syncChargeSlots`, `Update` | `match` | Registers deadlines, emits dynamic `391111`/`391311`/`391100` on slot 0 |
| `defer_hit`, `defer_heal`, `_settle` | `DeferHit`, `DeferHeal`, `HealMultiplier`, `spend` | `match` | Deferred 1000ms damage/heal ledger, 1.25x heal, 0.75x damage, `359301` death floor |
| `dodge_projectile`, `_refund` | `DodgeProjectile`, `refund` | `match` | 25% dodge chance, 250ms ICD, 5% charge refund + 5% missing HP heal |
| `cast`, `_flight`, `interrupt`, `on_control` | `Cast`, `HandleFlight`, `Interrupt`, `OnControl`, `erase` | `match` | Spread/empowered basic, E hook pull, Space ready+erase+stealth hit, R strip erase |

## Cross-package callers/callees audit

- Callers / wiring (`actor.go`): `executeCast` respects `HandlesSlot0Cast()` and `CooldownPacket`; `DeferHit`/`DeferHeal`/`HealMultiplier`/`DodgeProjectile` wired in `actor.go`.
- Shared helpers / lifecycle hook order: `nextCharges`, `passiveReadyAt`, `ledger.end`, and `dash.end` registered in `Arena.Deadlines` and shifted by `ShiftAll`.
- Pause/Resume `ShiftAll` & `Deadline` / concurrency (`-race`): verified safe under `-race`.

## Known Python bugs ported faithfully

- `OnSpawn` resets charges `[2, 3, 2]` and `passiveReadyAt`; `dare_space` hits stealthed enemies in `192px`.

## Python-oracle verification

- Verified against `server/domain/actions/daredevil_actions.py` in `daredevil_parity_test.go` and `TestGoldenDiffAll81M6Tanks` (`10000115_DaredevilActions`).

## Tests added / run

- Added `server-go/internal/domain/tanks/daredevil_parity_test.go` (`TestDaredevilSlot0RejectLedgerSpaceStealthAndChargeCDR`).
- `cd /opt/project/BangBang_Offline/server-go && gofmt -w internal/domain/tanks/daredevil*.go && go test -race -count=1 -run "Test.*Daredevil|TestGoldenDiffAll81M6Tanks" ./internal/domain/tanks/...` -> PASS
