# Parity review: `tank_erlang` (`10000087`)

- **Python Oracle:** `server/domain/actions/erlang_actions.py` (`ErlangActions`)
- **Go Implementation:** `server-go/internal/domain/tanks/erlang.go` (`ErlangBehavior`)
- **Dedicated E2E Parity Tests:** `server-go/internal/domain/tanks/erlang_parity_test.go`
- **Guideline:** `docs/agents/parity-bug-hunting.md`
- **Date:** 2026-11-24
- **Status:** verified

## Findings

| # | Severity | Area | Python behaviour | Go behaviour | Fix |
|---|---|---|---|---|---|
| 1 | HIGH | `HandlesSlot0Cast` & `IsReady` | Rejected slot-0 casts return `[]`; `ready` blocks actions | Missing `HandlesSlot0Cast()` and `IsReady()` | Added `HandlesSlot0Cast() bool` and `IsReady() bool` (`erlang.go:42-46`) |
| 2 | HIGH | `syncCooldownSlots`, CDR & `S1572` guard | `skill_cooldown(base, slot)` applies slot-aware CDR; single `S1572` | Missing `syncCooldownSlots`; `skillCooldown` missed `slot`; unconditional `emitCD` | Added `syncCooldownSlots`, `self.SkillCooldown(a, baseCD, slot)`, and `a.ActiveCaster != self` guard |
| 3 | HIGH | Stealth AoE & `npc_template` heal filter | `enemies(self, area=True)` hits stealthed enemies; `npc_template` half-heal | `areaEnemyTargets`/`coneEnemyTargets` skipped stealthed; `IsNPC` missed summons/map objects | Iterated `ActorsInOrder()` live for E blink, R, and Space phases; checked `NPCTemplateID`/`IsNPC`/`IsSummon`/`IsMapObject` in `hitTarget` |

## Function map

| Python (`ErlangActions`) | Go (`ErlangBehavior`) | Status | Notes |
|---|---|---|---|
| `SLOTS`, `__init__` | `erlangSlots`, `newErlangBehavior`, `HandlesSlot0Cast`, `IsReady` | `match` | Initializes `phase: 1` and lifecycle hooks |
| `on_spawn`, `_cooldown`, `update` | `OnSpawn`, `CooldownPacket`, `emitCD`, `Update` | `match` | Registers `phaseEnd`/`phaseGap`, syncs `361801`/`361601`/`361701` slots |
| `_hit`, `_bullet_hit`, `_flight` | `hitTarget`, `HandleFlight`, `dropDog` | `match` | `361403` mark bonus + 10% E CD reduction + 1.5% heal; `361701` decay |
| `cast`, `erlang_ready`, `erlang_landing`, `interrupt` | `Cast`, `queueLanding`, `Interrupt`, `OnControl` | `match` | Travelling dog E + blink, 3-phase Space cone/waves, R AoE + landing stun |

## Cross-package callers/callees audit

- Callers / wiring (`actor.go`): `executeCast` respects `HandlesSlot0Cast()` and `CooldownPacket`.
- Shared helpers / lifecycle hook order: `phaseEnd` and `phaseGap` registered in `Arena.Deadlines`.
- Pause/Resume `ShiftAll` & `Deadline` / concurrency (`-race`): verified safe under `-race`.

## Known Python bugs ported faithfully

- E blink (`361801`), Space cones (`361301`/`361601`), and R AoE (`361401`) hit stealthed targets via `enemies(self, area=True)`.

## Python-oracle verification

- Verified against `server/domain/actions/erlang_actions.py` in `erlang_parity_test.go` and `TestGoldenDiffAll81M6Tanks` (`10000087_ErlangActions`).

## Tests added / run

- Added `server-go/internal/domain/tanks/erlang_parity_test.go` (`TestErlangSlot0RejectDogBlinkSpacePhasesAndRStealthAoE`).
- `cd /opt/project/BangBang_Offline/server-go && gofmt -w internal/domain/tanks/erlang*.go && go test -race -count=1 -run "Test.*Erlang|TestGoldenDiffAll81M6Tanks" ./internal/domain/tanks/...` -> PASS
