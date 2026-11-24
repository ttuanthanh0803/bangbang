# Parity review: `tank_diaochan` (`10000074`)

- **Python Oracle:** `server/domain/actions/diaochan_actions.py` (`DiaoChanActions`)
- **Go Implementation:** `server-go/internal/domain/tanks/diaochan.go` (`DiaoChanBehavior`)
- **Dedicated E2E Parity Tests:** `server-go/internal/domain/tanks/diaochan_parity_test.go`
- **Guideline:** `docs/agents/parity-bug-hunting.md`
- **Date:** 2026-11-24
- **Status:** verified

## Findings

| # | Severity | Area | Python behaviour | Go behaviour | Fix |
|---|---|---|---|---|---|
| 1 | HIGH | `HandlesSlot0Cast` & `IsReady` | Rejected slot-0 casts return `[]`; `ready`/`dash` block actions | Missing `HandlesSlot0Cast()` and `IsReady()` | Added `HandlesSlot0Cast() bool` and `IsReady() bool` (`diaochan.go:47-51`) |
| 2 | HIGH | `syncSpaceSlot`, CDR & `S1572` guard | `skill_cooldown(base, slot)` applies slot-aware CDR; single `S1572` | Missing `syncSpaceSlot`; `skillCooldown` missed `slot`; unconditional `emitCD` | Added `syncSpaceSlot`, `syncCooldownSlots`, `self.SkillCooldown(a, baseCD, slot)`, and `a.ActiveCaster != self` guard |
| 3 | HIGH | `ProjectileBlockedInArena` & `queueFlowers` filter | `projectile_blocked(target, now)`; `npc_template` check on flowers | Used `ProjectileBlocked`; checked only `IsNPC` on flowers | Switched to `ProjectileBlockedInArena` and `NPCTemplateID != 0 || IsNPC || IsSummon || IsMapObject` |

## Function map

| Python (`DiaoChanActions`) | Go (`DiaoChanBehavior`) | Status | Notes |
|---|---|---|---|
| `SLOTS`, `MARKS`, `__init__` | `diaoChanSlots`, `diaoChanMarks`, `newDiaoChanBehavior` | `match` | Initializes `spaceCount: 3` and lifecycle hooks |
| `on_spawn`, `_cooldown`, `update` | `OnSpawn`, `CooldownPacket`, `syncSpaceSlot`, `Update` | `match` | Registers `spaceNextCharge`, `8000ms` Space charge regen with CDR |
| `_mark`, `_impact`, `_charm` | `applyMark`, `impact`, `stepCharm` | `match` | 4-stack lotus detonation (`192px` true AoE), 30% E/R CD refund, 1000ms R charm pull |
| `_flight` (`348211`/`348301`/`348311`/`348401`) | `HandleFlight` | `match` | Homing flowers, outbound & returning homing fans, charm kiss |
| `cast`, `diao_cast`, `diao_flowers`, `interrupt` | `Cast`, `queueFlowers`, `Interrupt` | `match` | 100ms ready windup -> E dash+flowers, Space 3 fans, R kiss |

## Cross-package callers/callees audit

- Callers / wiring (`actor.go`): `executeCast` respects `HandlesSlot0Cast()` and `CooldownPacket`; `CheckAbsorbed` & `ProjectileBlockedInArena` wired.
- Shared helpers / lifecycle hook order: `spaceNextCharge`, `ch.end`, and `ret` deadlines registered in `Arena.Deadlines`.
- Pause/Resume `ShiftAll` & `Deadline` / concurrency (`-race`): verified safe under `-race`.

## Known Python bugs ported faithfully

- `OnSpawn` preserves `spaceCount` and `spaceNextCharge` across respawn.

## Python-oracle verification

- Verified against `server/domain/actions/diaochan_actions.py` in `diaochan_parity_test.go` and `TestGoldenDiffAll81M6Tanks` (`10000074_DiaoChanActions`).

## Tests added / run

- Added `server-go/internal/domain/tanks/diaochan_parity_test.go` (`TestDiaoChanSlot0RejectSpaceFansChargeCDRAndRCharm`).
- `cd /opt/project/BangBang_Offline/server-go && gofmt -w internal/domain/tanks/diaochan*.go && go test -race -count=1 -run "Test.*DiaoChan|TestGoldenDiffAll81M6Tanks" ./internal/domain/tanks/...` -> PASS
