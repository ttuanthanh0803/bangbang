# Parity review: `tank_dracula` (`10000057`)

- **Python Oracle:** `server/domain/actions/dracula_actions.py` (`DraculaActions`)
- **Go Implementation:** `server-go/internal/domain/tanks/dracula.go` (`DraculaBehavior`)
- **Dedicated E2E Parity Tests:** `server-go/internal/domain/tanks/dracula_parity_test.go`
- **Guideline:** `docs/agents/parity-bug-hunting.md`
- **Date:** 2026-11-24
- **Status:** verified

## Findings

| # | Severity | Area | Python behaviour | Go behaviour | Fix |
|---|---|---|---|---|---|
| 1 | HIGH | `HandlesSlot0Cast` & `IsReady` | Rejected slot-0 casts return `[]`; `ready` blocks actions | Missing `HandlesSlot0Cast()` and `IsReady()` | Added `HandlesSlot0Cast() bool` and `IsReady() bool` (`dracula.go:72-76`) |
| 2 | HIGH | `syncCooldownSlots`, CDR & `S1572` guard | `skill_cooldown(base, slot)` applies slot-aware CDR; single `S1572` | Missing `syncCooldownSlots`; `skillCooldown` missed `slot`; unconditional `emitCD` | Added `syncCooldownSlots`, `self.SkillCooldown(a, baseCD, slot)`, and `a.ActiveCaster != self` guard |
| 3 | HIGH | Bat stealth AoE & target filter | `enemies(self, area=True)` hits stealthed enemies in `120px`; `npc_template` filter on 2/10 | `areaEnemyTargets` skipped stealthed enemies; `IsNPC` missed summons/map objects | Iterated `ActorsInOrder()` live for bat burst (`endBat`, `Cast` slot 1), checked `NPCTemplateID`/`IsNPC`/`IsSummon`/`IsMapObject` on slots 2/10 |

## Function map

| Python (`DraculaActions`) | Go (`DraculaBehavior`) | Status | Notes |
|---|---|---|---|
| `SLOTS`, `__init__` | `draculaSlots`, `newDraculaBehavior`, `HandlesSlot0Cast`, `IsReady` | `match` | Initializes `ready`/`bat`/`link`/`regen`/`dots` |
| `on_spawn`, `_cooldown` | `OnSpawn`, `CooldownPacket`, `emitCD`, `syncCooldownSlots` | `match` | Registers `loanEnd`, emits `332221` during bat |
| `_dot`, `_hit`, `dracula_dot`, `dracula_regen` | `applyDot`, `hit`, `queueDot`, `queueRegen`, `vampireRatio` | `match` | `1%` MaxHP true DoT + `1%` regen + missing-HP spell-vamp |
| `_loan`, `_end_link`, `clear_loans`, `dracula_link` | `StatLoanDelta`, `TargetStatLoanDelta`, `endLink`, `clearLoans`, `queueLink` | `match` | Bilateral 10% iAttack/iArmor loan with version/stasis validation |
| `cast`, `dracula_bat`, `dracula_swap`, `interrupt` | `Cast`, `queueBat`, `unlock`, `Interrupt`, `OnControl`, `OnTargetDeath` | `match` | Bat swarm (`332211`), 1500ms ritual HP% swap with `359301` death floor |

## Cross-package callers/callees audit

- Callers / wiring (`actor.go`): `executeCast` respects `HandlesSlot0Cast()` and `CooldownPacket`; `StatLoanDelta`/`TargetStatLoanDelta` and `DraculaRitualActive` wired.
- Shared helpers / lifecycle hook order: `loanEnd`, `reg.end`, `mark.end`, `cast.begin`/`end`/`nextTickAt` registered in `Arena.Deadlines`.
- Pause/Resume `ShiftAll` & `Deadline` / concurrency (`-race`): verified safe under `-race`.

## Known Python bugs ported faithfully

- Bat initial/end burst (`120px`) uses `enemies(self, area=True)` hitting stealthed targets inside radius.

## Python-oracle verification

- Verified against `server/domain/actions/dracula_actions.py` in `dracula_parity_test.go` and `TestGoldenDiffAll81M6Tanks` (`10000057_DraculaActions`).

## Tests added / run

- Added `server-go/internal/domain/tanks/dracula_parity_test.go` (`TestDraculaSlot0RejectBatStealthHitLinkLoansAndSpaceSwap`).
- `cd /opt/project/BangBang_Offline/server-go && gofmt -w internal/domain/tanks/dracula*.go && go test -race -count=1 -run "Test.*Dracula|TestGoldenDiffAll81M6Tanks" ./internal/domain/tanks/...` -> PASS
