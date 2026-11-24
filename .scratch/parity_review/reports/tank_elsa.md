# Parity review: `tank_elsa` (`10000106`)

- **Python Oracle:** `server/domain/actions/elsa_actions.py` (`ElsaActions`)
- **Go Implementation:** `server-go/internal/domain/tanks/elsa.go` (`ElsaBehavior`)
- **Dedicated E2E Parity Tests:** `server-go/internal/domain/tanks/elsa_parity_test.go`
- **Guideline:** `docs/agents/parity-bug-hunting.md`
- **Date:** 2026-11-24
- **Status:** verified

## Findings

| # | Severity | Area | Python behaviour | Go behaviour | Fix |
|---|---|---|---|---|---|
| 1 | HIGH | `HandlesSlot0Cast` & `IsReady` | Rejected slot-0 casts return `[]`; `ready`/`channel` block actions | Missing `HandlesSlot0Cast()` and `IsReady()` | Added `HandlesSlot0Cast() bool` and `IsReady() bool` (`elsa.go:44-48`) |
| 2 | HIGH | `syncRSlot`, CDR & `S1572` guard | `skill_cooldown(base, slot)` applies slot-aware CDR; single `S1572` | Missing `syncRSlot`; `skillCooldown` missed `slot`; unconditional `emitCD` | Added `syncRSlot`, `syncCooldownSlots`, `self.SkillCooldown(a, baseCD, slot)`, and `a.ActiveCaster != self` guard |
| 3 | HIGH | Stealth AoE & building filter | `enemies(self, area=True)` hits stealthed enemies; `npc_template in (20017, 20006)` | `areaEnemyTargets`/`coneEnemyTargets` skipped stealthed; `queueWave` checked `TankID` instead of `NPCTemplateID` | Iterated `ActorsInOrder()` live for R/E/Space and checked `NPCTemplateID` (`elsa.go:336, 376, 408`) |

## Function map

| Python (`ElsaActions`) | Go (`ElsaBehavior`) | Status | Notes |
|---|---|---|---|
| `SLOTS`, `__init__` | `elsaSlots`, `newElsaBehavior`, `HandlesSlot0Cast`, `IsReady` | `match` | Initializes `rCount: 2`, `hitCaps` |
| `on_spawn`, `_cooldown`, `update` | `OnSpawn`, `CooldownPacket`, `syncRSlot`, `Update` | `match` | Emits `381501` during Space channel, `8000ms` R charge regen with CDR |
| `limit_hit`, `_mark`, `_hit`, `on_skill_damage` | `LimitHit`, `markTarget`, `hit`, `OnSkillDamage` | `match` | 15% MaxHP per-bullet cap, 1.5x damage + 25% stun on marked targets |
| `cast`, `elsa_e`, `elsa_ring`, `elsa_wave`, `interrupt` | `Cast`, `queueWave`, `Interrupt`, `OnControl` | `match` | E cone push, Space 5-wave cancellable channel, R ring (`381401`/`381403`) |

## Cross-package callers/callees audit

- Callers / wiring (`actor.go`): `executeCast` respects `HandlesSlot0Cast()` and `CooldownPacket`; `LimitHit` and `OnSkillDamage` wired.
- Shared helpers / lifecycle hook order: `rNextCharge` and `cast.begin` registered in `Arena.Deadlines`.
- Pause/Resume `ShiftAll` & `Deadline` / concurrency (`-race`): verified safe under `-race`.

## Known Python bugs ported faithfully

- E cone, Space waves, and R ring hit stealthed targets via `enemies(self, area=True)`.

## Python-oracle verification

- Verified against `server/domain/actions/elsa_actions.py` in `elsa_parity_test.go` and `TestGoldenDiffAll81M6Tanks` (`10000106_ElsaActions`).

## Tests added / run

- Added `server-go/internal/domain/tanks/elsa_parity_test.go` (`TestElsaSlot0RejectRChargesStealthHitAndSpaceWaves`).
- `cd /opt/project/BangBang_Offline/server-go && gofmt -w internal/domain/tanks/elsa*.go && go test -race -count=1 -run "Test.*Elsa|TestGoldenDiffAll81M6Tanks" ./internal/domain/tanks/...` -> PASS
