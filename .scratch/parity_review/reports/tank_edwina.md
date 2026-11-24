# Parity review: `tank_edwina` (`10000066`)

- **Python Oracle:** `server/domain/actions/edwina_actions.py` (`EdwinaActions`)
- **Go Implementation:** `server-go/internal/domain/tanks/edwina.go` (`EdwinaBehavior`)
- **Dedicated E2E Parity Tests:** `server-go/internal/domain/tanks/edwina_parity_test.go`
- **Guideline:** `docs/agents/parity-bug-hunting.md`
- **Date:** 2026-11-24
- **Status:** verified

## Findings

| # | Severity | Area | Python behaviour | Go behaviour | Fix |
|---|---|---|---|---|---|
| 1 | HIGH | `Init` dead method | `combatUntil` registered with clock | `Init` was never called by `Arena`, leaving `combatUntil` unregistered | Moved `a.RegisterDeadline(&t.combatUntil)` into `OnSpawn` (`edwina.go:96`) |
| 2 | HIGH | `HandlesSlot0Cast` & `IsReady` | Rejected slot-0 casts return `[]`; `ready` blocks actions | Missing `HandlesSlot0Cast()` and `IsReady()` | Added `HandlesSlot0Cast() bool` and `IsReady() bool` (`edwina.go:49-52`) |
| 3 | HIGH | `CooldownPacket`, CDR & `S1572` guard | `skill_cooldown(base, slot)` applies slot-aware CDR; single `S1572` | Missing `CooldownPacket` & slot sync; `skillCooldown` missed `slot`; unconditional `emitCD` | Added `CooldownPacket`, `syncCooldownSlots`, `self.SkillCooldown(a, baseCD, slot)`, and `a.ActiveCaster != self` guard |
| 4 | HIGH | Stealth AoE `enemies(self, area=True)` | E aura and Space sword/field hit stealthed targets | `areaEnemyTargets` / `edwinaStripEnemies` skipped stealthed targets | Iterated `ActorsInOrder()` live without `IsAreaTargetable` filter in `stepAura` and `edwinaStripEnemies` |

## Function map

| Python (`EdwinaActions`) | Go (`EdwinaBehavior`) | Status | Notes |
|---|---|---|---|
| `SLOTS`, `__init__` | `edwinaSlots`, `NewEdwinaBehavior`, `HandlesSlot0Cast`, `IsReady` | `match` | Initializes `channel`, `ready`, `combatUntil` |
| `on_spawn`, `edwina_idle`, `_resource` | `OnSpawn`, `stepIdle`, `resource`, `OnCombat`, `BlockHit` | `match` | Out-of-combat 3% HP + 5 MP idle regen; 5s combat timer |
| `_cooldown`, `_end_channel`, `edwina_aura` | `CooldownPacket`, `emitCD`, `endChannel`, `stepAura` | `match` | Mobile E (`341221`) 10 MP/500ms drain, 30% vamp + stacking slow `341212` |
| `cast` (0/1/2/10), `edwina_sword`, `edwina_field` | `Cast`, `edwinaStripEnemies`, `Interrupt` | `match` | Space 500ms immune windup -> 6000ms sword field (`12x` 500ms); R dash + 5x heal/MP |

## Cross-package callers/callees audit

- Callers / wiring (`actor.go`): `executeCast` respects `HandlesSlot0Cast()` and `CooldownPacket`; `DamageImmune`/`CCImmune`/`RejectBuff`/`BlockHit`/`OnCombat` wired.
- Shared helpers / lifecycle hook order: `combatUntil` and `sw.end` registered in `Arena.Deadlines`.
- Pause/Resume `ShiftAll` & `Deadline` / concurrency (`-race`): verified safe under `-race`.

## Known Python bugs ported faithfully

- `edwina_aura` and `edwina_sword`/`edwina_field` use `enemies(self, area=True)` hitting stealthed targets.

## Python-oracle verification

- Verified against `server/domain/actions/edwina_actions.py` in `edwina_parity_test.go` and `TestGoldenDiffAll81M6Tanks` (`10000066_EdwinaActions`).

## Tests added / run

- Added `server-go/internal/domain/tanks/edwina_parity_test.go` (`TestEdwinaSlot0RejectEAuraSpaceStealthFieldAndR`).
- `cd /opt/project/BangBang_Offline/server-go && gofmt -w internal/domain/tanks/edwina*.go && go test -race -count=1 -run "Test.*Edwina|TestGoldenDiffAll81M6Tanks" ./internal/domain/tanks/...` -> PASS
