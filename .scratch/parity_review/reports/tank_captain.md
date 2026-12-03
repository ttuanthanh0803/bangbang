# Parity review: `tank_captain` (`10000031`)

- **Python Oracle:** `server/domain/actions/captain_actions.py` (`CaptainActions`)
- **Go Implementation:** `server-go/internal/domain/tanks/captain.go` (`CaptainBehavior`)
- **Dedicated E2E Parity Tests:** `server-go/internal/domain/tanks/captain_parity_test.go`
- **Guideline:** `docs/agents/parity-bug-hunting.md`
- **Date:** 2026-11-24
- **Status:** verified

## Findings

| # | Severity | Area | Python behaviour | Go behaviour | Fix |
|---|---|---|---|---|---|
| 1 | HIGH | `Init` dead method | `e_next_charge` registered with clock | `Init` was never called by `Arena`, leaving `eNextCharge` unregistered | Moved `a.RegisterDeadline(&t.eNextCharge)` into `OnSpawn` (`captain.go:96`) |
| 2 | HIGH | `HandlesSlot0Cast` & `IsReady` | Rejected slot-0 casts return `[]`; `ready` blocks actions | Missing `HandlesSlot0Cast()` and `IsReady()` | Added `HandlesSlot0Cast() bool` and `IsReady() bool` (`captain.go:38-41`) |
| 3 | HIGH | `CooldownPacket`, `Charges` & CDR | `S1572` carries `e_count`/`e_next_charge` on slot 1; `skill_cooldown(base, slot)` | Missing `CooldownPacket` & `syncESlot`; `skillCooldown(a, baseCD)` bypassed slot rules; unconditional `emitCD` | Implemented `CooldownPacket`, `syncESlot`, `self.SkillCooldown(a, baseCD, slot)`, and `a.ActiveCaster != self` guard |
| 4 | HIGH | `ProjectileBlockedInArena` | `projectile_blocked(target, now)` respects arena barriers | Used `self.ProjectileBlocked` instead of `ProjectileBlockedInArena` | Switched to `self.ProjectileBlockedInArena(a, tgt, proj.Basic, nowMS)` (`captain.go:205`) |

## Function map

| Python (`CaptainActions`) | Go (`CaptainBehavior`) | Status | Notes |
|---|---|---|---|
| `SLOTS`, `__init__` | `captainSlots`, `NewCaptainBehavior`, `HandlesSlot0Cast`, `IsReady` | `match` | Initializes `eCount: 2` and `ready: nil` |
| `on_spawn`, `command_aura` | `OnSpawn`, `stepCommandAura`, `allies` | `match` | Registers `eNextCharge`, applies `323101`, 1000ms aura ticks |
| `_cooldown`, `update` | `CooldownPacket`, `emitCD`, `syncESlot`, `Update` | `match` | Emits `S1572` with `eCount`/`eNextCharge`, CDR on `8000ms` charge regen |
| `_flight` (`323201`/`323211`) | `HandleFlight` | `match` | Outbound + homing return boomerang with `-1200ms` charge refund |
| `cast`, `courage`, `shield_decay`, `interrupt` | `Cast`, `decayShield`, `Interrupt`, `RemoveBuff` | `match` | 500ms Space ready (`10000ms` interrupt CD), `7.2*power` shield + 10x 500ms decay, R ally buff `1250ms` |

## Cross-package callers/callees audit

- Callers / wiring (`actor.go`): `executeCast` respects `HandlesSlot0Cast()` and `CooldownPacket`; `ReduceENextCharge` / `TeamSpaceCooldowns` compatible via `syncESlot`.
- Shared helpers / lifecycle hook order: `eNextCharge` registered in `OnSpawn`, shifted cleanly by `Arena.ShiftAll`.
- Pause/Resume `ShiftAll` & `Deadline` / concurrency (`-race`): verified safe under `-race`.

## Known Python bugs ported faithfully

- `on_spawn` preserves `e_count`/`e_next_charge` across respawn; outbound & return boomerang (`323201`/`323211`) ignore walls.

## Python-oracle verification

- Verified against `server/domain/actions/captain_actions.py` in `captain_parity_test.go` and `TestGoldenDiffAll81M6Tanks` (`10000031_CaptainActions`).

## Tests added / run

- Added `server-go/internal/domain/tanks/captain_parity_test.go` (`TestCaptainSlot0RejectEBoomerangCDRAndShiftAll`, `TestCaptainSpaceCourageAndR`).
- `cd /opt/project/BangBang_Offline/server-go && gofmt -w internal/domain/tanks/captain*.go && go test -race -count=1 -run "Test.*Captain|TestGoldenDiffAll81M6Tanks" ./internal/domain/tanks/...` -> PASS
