# Parity review: `tank_chopper` (`10000029`)

- **Python Oracle:** `server/domain/actions/chopper_actions.py` (`ChopperActions`)
- **Go Implementation:** `server-go/internal/domain/tanks/chopper.go` (`ChopperBehavior`)
- **Dedicated E2E Parity Tests:** `server-go/internal/domain/tanks/chopper_parity_test.go`
- **Guideline:** `docs/agents/parity-bug-hunting.md`
- **Date:** 2026-11-24
- **Status:** verified

## Findings

| # | Severity | Area | Python behaviour | Go behaviour | Fix |
|---|---|---|---|---|---|
| 1 | HIGH | `Init` dead method | `r_next_charge` registered with clock | `Init` was never called by `Arena`, leaving `rNextCharge` unregistered | Moved `a.RegisterDeadline(&t.rNextCharge)` into `OnSpawn` (`chopper.go:97`) |
| 2 | HIGH | `HandlesSlot0Cast` | Rejected slot-0 casts return `[]` | Missing `HandlesSlot0Cast()` allowed generic fallback on rejected slot 0 | Added `HandlesSlot0Cast() bool { return true }` (`chopper.go:41`) |
| 3 | HIGH | `CooldownPacket`, `syncRSlot` & CDR | `S1572` carries `r_count`/`r_next_charge` on slot 10; `skill_cooldown(base, slot)` | Missing `CooldownPacket` & `syncRSlot`; `skillCooldown(a, baseCD)` missed `slot`; unconditional `emitCD` | Implemented `CooldownPacket`, `syncRSlot`, `self.SkillCooldown(a, baseCD, slot)`, and `a.ActiveCaster != self` guard |
| 4 | HIGH | `ProjectileBlockedInArena` | `projectile_blocked(target, now)` checks arena barriers | Used `self.ProjectileBlocked` instead of `ProjectileBlockedInArena` | Switched to `self.ProjectileBlockedInArena(a, tgt, proj.Basic, nowMS)` (`chopper.go:162`) |

## Function map

| Python (`ChopperActions`) | Go (`ChopperBehavior`) | Status | Notes |
|---|---|---|---|
| `SLOTS`, `__init__` | `chopperSlots`, `NewChopperBehavior`, `HandlesSlot0Cast` | `match` | Initializes `rCount: 2` and `shieldEpoch` |
| `on_spawn`, `on_shield_break`, `on_death` | `OnSpawn`, `OnShieldBreak`, `OnDeath` | `match` | `0.25*maxHP` shield `304111`, 15s return timer guarded by `shieldEpoch` |
| `_cooldown`, `update` | `CooldownPacket`, `emitCD`, `syncRSlot`, `Update` | `match` | R charge regen `8000ms` with CDR, `S1572` on slot 10 |
| `_flight` (`304401`) | `HandleFlight` | `match` | Wave push `240px` at `480` speed + energy damage, wall-stopped |
| `cast` (0/1/2/10), `heal_aura`, `interrupt` | `Cast`, `Interrupt` | `match` | E single-target heal (`2.6*power`), Space mobile aura (`0.7*power` x 12), R wave (`2.26*power`) |

## Cross-package callers/callees audit

- Callers / wiring (`actor.go`): `executeCast` respects `HandlesSlot0Cast()` and `CooldownPacket`; `OnShieldBreak` wired for `304111`.
- Shared helpers / lifecycle hook order: `rNextCharge` registered in `OnSpawn` and shifted cleanly by `Arena.ShiftAll`.
- Pause/Resume `ShiftAll` & `Deadline` / concurrency (`-race`): verified safe under `-race`.

## Known Python bugs ported faithfully

- `OnSpawn` preserves `rCount`/`rNextCharge` across respawn.

## Python-oracle verification

- Verified against `server/domain/actions/chopper_actions.py` in `chopper_parity_test.go` and `TestGoldenDiffAll81M6Tanks` (`10000029_ChopperActions`).

## Tests added / run

- Added `server-go/internal/domain/tanks/chopper_parity_test.go` (`TestChopperSpawnShieldSlot0RejectHealAuraAndRWave`).
- `cd /opt/project/BangBang_Offline/server-go && gofmt -w internal/domain/tanks/chopper*.go && go test -race -count=1 -run "Test.*Chopper|TestGoldenDiffAll81M6Tanks" ./internal/domain/tanks/...` -> PASS
