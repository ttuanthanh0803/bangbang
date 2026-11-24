# Parity review: `tank_firegod` (`10000105`)

- **Python Oracle:** `server/domain/actions/firegod_actions.py` (`FireGodActions`)
- **Go Implementation:** `server-go/internal/domain/tanks/firegod.go` (`FireGodBehavior`)
- **Dedicated E2E Parity Tests:** `server-go/internal/domain/tanks/firegod_parity_test.go`
- **Guideline:** `docs/agents/parity-bug-hunting.md`
- **Date:** 2026-11-24
- **Status:** verified

## Findings

| # | Severity | Area | Python behaviour | Go behaviour | Fix |
|---|---|---|---|---|---|
| 1 | HIGH | `HandlesSlot0Cast` & `IsReady` | Rejected slot-0 casts return `[]`; `ready`/`jump` block actions | Missing `HandlesSlot0Cast()` and `IsReady()` | Added `HandlesSlot0Cast() bool` and `IsReady() bool` (`firegod.go:58-62`) |
| 2 | HIGH | `syncCooldownSlots`, CDR & `S1572` guard | `skill_cooldown(base, slot)` applies slot-aware CDR; single `S1572` | Missing `syncCooldownSlots`; `skillCooldown` missed `slot`; unconditional `emitCD` | Added `syncCooldownSlots`, `self.SkillCooldown(a, baseCD, slot)`, and `a.ActiveCaster != self` guard |

## Function map

| Python (`FireGodActions`) | Go (`FireGodBehavior`) | Status | Notes |
|---|---|---|---|
| `SLOTS`, `BURNS`, `__init__` | `fireGodSlots`, `fireGodBurns`, `newFireGodBehavior` | `match` | Initializes `marks`, `ready`, `jump`, `trail` |
| `on_spawn`, `_cooldown`, `remove_buff` | `OnSpawn`, `CooldownPacket`, `emitBasicSlot`, `RemoveBuff` | `match` | Swaps slot 0 to `380141..380143` during R melee stages |
| `_burn`, `fire_dot`, `on_target_death`, `burning_count` | `burn`, `queueDot`, `OnTargetDeath`, `BurningCount`, `DamageBonus`, `AttrBonus` | `match` | 1-5 stack burn DoT + 5-stack confuse (`380126`/`380127`) + death blast + 10%/burn bonus |
| `_begin_trail`, `fire_trail`, `fire_lava` | `beginTrail`, `queueTrail`, `queueLava` | `match` | Finite 2000ms lava trail (`380144`) applying burn every 1000ms for 6000ms |
| `cast`, `_radial`, `interrupt` | `Cast`, `radial`, `Interrupt`, `Update` | `match` | R 3-stage melee combo, E 300ms ready + leap + radial, Space 2000ms delayed burst |

## Cross-package callers/callees audit

- Callers / wiring (`actor.go`): `executeCast` respects `HandlesSlot0Cast()` and `CooldownPacket`; `DamageBonus` and `AttrBonus(5)` wired.
- Shared helpers / lifecycle hook order: `mark.end`, `mark.nextStackAt`, and `tr.end` registered in `Arena.Deadlines`.
- Pause/Resume `ShiftAll` & `Deadline` / concurrency (`-race`): verified safe under `-race`.

## Known Python bugs ported faithfully

- `AttrBonus(5)` subtracts `0.1` when `380146` is active while `DamageBonus` supplies `1 + 0.1*burningCount`.

## Python-oracle verification

- Verified against `server/domain/actions/firegod_actions.py` in `firegod_parity_test.go` and `TestGoldenDiffAll81M6Tanks` (`10000105_FireGodActions`).

## Tests added / run

- Added `server-go/internal/domain/tanks/firegod_parity_test.go` (`TestFireGodSlot0RejectEJumpBurnMarksAndRMeleeStages`).
- `cd /opt/project/BangBang_Offline/server-go && gofmt -w internal/domain/tanks/firegod*.go && go test -race -count=1 -run "Test.*FireGod|TestGoldenDiffAll81M6Tanks" ./internal/domain/tanks/...` -> PASS
