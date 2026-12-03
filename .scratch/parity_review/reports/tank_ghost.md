# Parity review: `tank_ghost` (`10000038`)

- **Python Oracle:** `server/domain/actions/ghost_actions.py` (`GhostActions`)
- **Go Implementation:** `server-go/internal/domain/tanks/ghost.go` (`GhostBehavior`)
- **Dedicated E2E Parity Tests:** `server-go/internal/domain/tanks/ghost_parity_test.go`
- **Guideline:** `docs/agents/parity-bug-hunting.md`
- **Date:** 2026-11-24
- **Status:** verified

## Findings

| # | Severity | Area | Python behaviour | Go behaviour | Fix |
|---|---|---|---|---|---|
| 1 | HIGH | `Init` dead method | `passive_ready_at` registered with clock | `Init` was never called by `Arena`, leaving `passiveReadyAt` unregistered | Moved `a.RegisterDeadline(&t.passiveReadyAt)` into `OnSpawn` (`ghost.go:71`) |
| 2 | HIGH | `HandlesSlot0Cast` & `IsReady` | Rejected slot-0 casts return `[]`; `channel` blocks actions | Missing `HandlesSlot0Cast()` and `IsReady()` | Added `HandlesSlot0Cast() bool` and `IsReady() bool` (`ghost.go:42-46`) |
| 3 | HIGH | `CooldownPacket`, CDR & `S1572` guard | `skill_cooldown(base, slot)` applies slot-aware CDR; single `S1572` | Missing `CooldownPacket` & slot sync; `skillCooldown` missed `slot`; unconditional `emitCD` | Added `CooldownPacket`, `syncCooldownSlots`, `self.SkillCooldown(a, baseCD, slot)`, and `a.ActiveCaster != self` guard |
| 4 | HIGH | Hellfire & Flame stealth AoE | `list(actors.values())` hits stealthed enemies | `areaEnemyTargets` skipped stealthed enemies | Iterated `ActorsInOrder()` live in `stepHellfire` (`ghost.go:190`) and `flame` (`ghost.go:240`) |

## Function map

| Python (`GhostActions`) | Go (`GhostBehavior`) | Status | Notes |
|---|---|---|---|
| `SLOTS`, `FORM_BUFFS`, `__init__` | `ghostSlots`, `ghostFormBuffs`, `NewGhostBehavior`, `HandlesSlot0Cast`, `IsReady` | `match` | Initializes `soul`, `channel`, `passiveReadyAt` |
| `commit_hp`, `_clear_form`, `_ember`, `hellfire` | `PreventLethalHit`, `clearForm`, `ember`, `stepHellfire` | `match` | Soul form (`1.5x` MaxHP, 10s ICD, CC cleanse), 9 embers -> 50% revival, death flame |
| `_flame`, `_flight` (`312201`) | `flame`, `HandleFlight` | `match` | E hook pull to 72px, R flame (`2.21*power` energy + `0.15*missing` true + 2s CD refund) |
| `cast`, `judgment`, `interrupt`, `on_target_death` | `Cast`, `stepJudgment`, `Interrupt`, `OnTargetDeath` | `match` | Space 2500ms channel (`5x` `1.5*power`), breaks on range > 264px or target death |

## Cross-package callers/callees audit

- Callers / wiring (`actor.go`): `executeCast` respects `HandlesSlot0Cast()` and `CooldownPacket`; `PreventLethalHit` wired.
- Shared helpers / lifecycle hook order: `passiveReadyAt` and `ch.end` registered in `Arena.Deadlines`.
- Pause/Resume `ShiftAll` & `Deadline` / concurrency (`-race`): verified safe under `-race`.

## Known Python bugs ported faithfully

- `stepHellfire` and `flame` hit stealthed targets inside `168px` / `192px`.

## Python-oracle verification

- Verified against `server/domain/actions/ghost_actions.py` in `ghost_parity_test.go` and `TestGoldenDiffAll81M6Tanks` (`10000038_GhostActions`).

## Tests added / run

- Added `server-go/internal/domain/tanks/ghost_parity_test.go` (`TestGhostSlot0RejectRFlameStealthSpaceChannelAndSoulForm`).
- `cd /opt/project/BangBang_Offline/server-go && gofmt -w internal/domain/tanks/ghost*.go && go test -race -count=1 -run "Test.*Ghost|TestGoldenDiffAll81M6Tanks" ./internal/domain/tanks/...` -> PASS
