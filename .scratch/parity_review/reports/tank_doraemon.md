# Parity review: `tank_doraemon` (`10000080`)

- **Python Oracle:** `server/domain/actions/doraemon_actions.py` (`DoraemonActions`)
- **Go Implementation:** `server-go/internal/domain/tanks/doraemon.go` (`DoraemonBehavior`)
- **Dedicated E2E Parity Tests:** `server-go/internal/domain/tanks/doraemon_parity_test.go`
- **Guideline:** `docs/agents/parity-bug-hunting.md`
- **Date:** 2026-11-24
- **Status:** verified

## Findings

| # | Severity | Area | Python behaviour | Go behaviour | Fix |
|---|---|---|---|---|---|
| 1 | HIGH | `Init` dead method | `passive_ready_at` registered with clock | `Init` was never called by `Arena`, leaving `passiveReadyAt` unregistered | Moved `a.RegisterDeadline(&t.passiveReadyAt)` into `OnSpawn` (`doraemon.go:96`) |
| 2 | HIGH | `HandlesSlot0Cast` & `IsReady` | Rejected slot-0 casts return `[]`; `ready` blocks actions | Missing `HandlesSlot0Cast()` and `IsReady()` | Added `HandlesSlot0Cast() bool` and `IsReady() bool` (`doraemon.go:70-74`) |
| 3 | HIGH | `CooldownPacket`, CDR & `S1572` guard | `skill_cooldown(base, slot)` applies slot-aware CDR; single `S1572` | Missing `CooldownPacket` & slot sync; `skillCooldown` missed `slot`; unconditional `emitCD` | Added `CooldownPacket`, `syncCooldownSlots`, `self.SkillCooldown(a, baseCD, slot)`, and `a.ActiveCaster != self` guard |
| 4 | HIGH | Space stealth AoE, `ProjectileBlockedInArena` & portal filter | `enemies(self, area=True)` hits stealthed enemies; `projectile_blocked`; `npc_template` portal filter | `areaEnemyTargets` skipped stealthed enemies; used `ProjectileBlocked`; `IsNPC` missed summons | Iterated `a.ActorsInOrder()` live for Space (`354301`), used `ProjectileBlockedInArena`, and checked `NPCTemplateID`/`IsNPC`/`IsSummon`/`IsMapObject` on portals |

## Function map

| Python (`DoraemonActions`) | Go (`DoraemonBehavior`) | Status | Notes |
|---|---|---|---|
| `SLOTS`, `__init__` | `doraemonSlots`, `NewDoraemonBehavior`, `HandlesSlot0Cast`, `IsReady` | `match` | Initializes portals, marks, reactions, and lifecycle hooks |
| `on_spawn`, `on_damage`, `_end_flight` | `OnSpawn`, `OnDamage`, `endFlight`, `IsUntargetable`, `AreaTargetableWhileUntargetable` | `match` | Low-HP flight `354121` untargetable with 30s ICD |
| `_mark`, `_trap_tick` | `mark`, `trapTick` | `match` | E/Space paired reaction (`10%` MaxHP true + `354304`), ally cleanse/heal/resource + enemy DoT |
| `_flight` (`354301`/`354401`) | `HandleFlight` | `match` | Space pull + stealth-hitting AoE; R portal spawn (`4000ms`) |
| `cast`, `dora_portal`, `dora_exit`, `interrupt` | `Cast`, `stepPortal`, `Interrupt`, `OnControl`, `Update` | `match` | One-use portal (`354404`), 1000ms travel to Doraemon + `2.13*power` heal |

## Cross-package callers/callees audit

- Callers / wiring (`actor.go`): `executeCast` respects `HandlesSlot0Cast()` and `CooldownPacket`; `DoraTravel` and `PortalSafeUntil` wired.
- Shared helpers / lifecycle hook order: `passiveReadyAt`, `mk.end`, `p.end`, `p.previous` registered in `Arena.Deadlines`.
- Pause/Resume `ShiftAll` & `Deadline` / concurrency (`-race`): verified safe under `-race`.

## Known Python bugs ported faithfully

- Space `354301` hits stealthed targets inside `168px` and triggers E/Space paired reactions cleanly.

## Python-oracle verification

- Verified against `server/domain/actions/doraemon_actions.py` in `doraemon_parity_test.go` and `TestGoldenDiffAll81M6Tanks` (`10000080_DoraemonActions`).

## Tests added / run

- Added `server-go/internal/domain/tanks/doraemon_parity_test.go` (`TestDoraemonSlot0RejectPassiveTrapSpaceStealthAndRPortal`).
- `cd /opt/project/BangBang_Offline/server-go && gofmt -w internal/domain/tanks/doraemon*.go && go test -race -count=1 -run "Test.*Doraemon|TestGoldenDiffAll81M6Tanks" ./internal/domain/tanks/...` -> PASS
