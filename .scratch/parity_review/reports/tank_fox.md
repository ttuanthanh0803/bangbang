# Parity review: `tank_fox` (`10000086`)

- **Python Oracle:** `server/domain/actions/fox_actions.py` (`FoxActions`)
- **Go Implementation:** `server-go/internal/domain/tanks/fox.go` (`FoxBehavior`)
- **Dedicated E2E Parity Tests:** `server-go/internal/domain/tanks/fox_parity_test.go`
- **Guideline:** `docs/agents/parity-bug-hunting.md`
- **Date:** 2026-11-24
- **Status:** verified

## Findings

| # | Severity | Area | Python behaviour | Go behaviour | Fix |
|---|---|---|---|---|---|
| 1 | HIGH | `HandlesSlot0Cast` & `IsReady` | Rejected slot-0 casts return `[]`; `ready` blocks actions | Missing `HandlesSlot0Cast()` and `IsReady()` | Added `HandlesSlot0Cast() bool` and `IsReady() bool` (`fox.go:46-50`) |
| 2 | HIGH | `syncChargeSlots`, CDR & `S1572` guard | `skill_cooldown(base, slot)` applies slot-aware CDR; single `S1572` | Missing `syncChargeSlots`; `skillCooldown` missed `slot`; unconditional `emitCD` | Added `syncChargeSlots`, `self.SkillCooldown(a, baseCD, slot)`, and `a.ActiveCaster != self` guard |
| 3 | HIGH | `ProjectileBlockedInArena` & `npc_template` filter | `projectile_blocked(target, now)`; `npc_template` filter on foxfire | Used `ProjectileBlocked`; checked only `IsNPC` on foxfire | Switched to `ProjectileBlockedInArena` (`CheckAbsorbed`) and checked `NPCTemplateID`/`IsNPC`/`IsSummon`/`IsMapObject` |

## Function map

| Python (`FoxActions`) | Go (`FoxBehavior`) | Status | Notes |
|---|---|---|---|
| `SLOTS`, `__init__` | `foxSlots`, `newFoxBehavior`, `HandlesSlot0Cast`, `IsReady` | `match` | Initializes `eCount: 3`, `spaceCount: 3` |
| `on_spawn`, `_cooldown`, `update` | `OnSpawn`, `CooldownPacket`, `syncChargeSlots`, `Update` | `match` | `6000ms` E & Space charge regen with CDR |
| `_stack_fire`, `fox_fire`, `on_bullet_hit` | `stackFire`, `queueFoxFire`, `OnBulletHit` | `match` | 5-stack foxfire (`360601`) x5 homing bolts with per-target 0.8x decay + `0.5*power` heal |
| `_flight` (`360401`), `_blink_hit`, `fox_blink` | `HandleFlight`, `blinkHit` | `match` | 3-wave E with 0.75x per-hit/per-target decay + `-300ms` E charge refund; Space 50ms blink AoE |
| `cast`, `interrupt` | `Cast`, `Interrupt` | `match` | Basic (`360100`), E waves (`360401`), Space blink (`360701`), R orb (`360201`) |

## Cross-package callers/callees audit

- Callers / wiring (`actor.go`): `executeCast` respects `HandlesSlot0Cast()` and `CooldownPacket`; `CheckAbsorbed` & `ProjectileBlockedInArena` wired.
- Shared helpers / lifecycle hook order: `eNextCharge`, `spaceNextCharge`, and `ff.end` registered in `Arena.Deadlines`.
- Pause/Resume `ShiftAll` & `Deadline` / concurrency (`-race`): verified safe under `-race`.

## Known Python bugs ported faithfully

- `OnSpawn` preserves `eCount`/`spaceCount` and charge clocks across respawn.

## Python-oracle verification

- Verified against `server/domain/actions/fox_actions.py` in `fox_parity_test.go` and `TestGoldenDiffAll81M6Tanks` (`10000086_FoxActions`).

## Tests added / run

- Added `server-go/internal/domain/tanks/fox_parity_test.go` (`TestFoxSlot0RejectEChargesSpaceBlinkFoxfireAndR`).
- `cd /opt/project/BangBang_Offline/server-go && gofmt -w internal/domain/tanks/fox*.go && go test -race -count=1 -run "Test.*Fox|TestGoldenDiffAll81M6Tanks" ./internal/domain/tanks/...` -> PASS
