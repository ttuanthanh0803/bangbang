# Parity review: `tank_gilgamesh` (`10000088`)

- **Python Oracle:** `server/domain/actions/gilgamesh_actions.py` (`GilgameshActions`)
- **Go Implementation:** `server-go/internal/domain/tanks/gilgamesh.go` (`GilgameshBehavior`)
- **Dedicated E2E Parity Tests:** `server-go/internal/domain/tanks/gilgamesh_parity_test.go`
- **Guideline:** `docs/agents/parity-bug-hunting.md`
- **Date:** 2026-11-24
- **Status:** verified

## Findings

| # | Severity | Area | Python behaviour | Go behaviour | Fix |
|---|---|---|---|---|---|
| 1 | HIGH | `HandlesSlot0Cast` | Rejected slot-0 casts return `[]` | Missing `HandlesSlot0Cast()` allowed generic fallback on rejected slot 0 | Added `HandlesSlot0Cast() bool { return true }` (`gilgamesh.go:56`) |
| 2 | HIGH | `CooldownPacket`, CDR & `S1572` guard | `skill_cooldown(base, slot)` applies slot-aware CDR; single `S1572` | Missing `CooldownPacket` & slot sync; `skillCooldown` missed `slot`; unconditional `emitCD` | Added `CooldownPacket`, `syncCooldownSlots`, `self.SkillCooldown(a, baseCD, slot)`, and `a.ActiveCaster != self` guard |
| 3 | HIGH | `stepField` stealth AoE | `enemies(self, area=True)` hits stealthed enemies | `areaEnemyTargets` skipped stealthed enemies | Iterated `ActorsInOrder()` live in `stepField` (`gilgamesh.go:177`) |

## Function map

| Python (`GilgameshActions`) | Go (`GilgameshBehavior`) | Status | Notes |
|---|---|---|---|
| `SLOTS`, `SPACE_BUFFS`, `__init__` | `gilgameshSlots`, `gilgameshSpaceBuffs`, `NewGilgameshBehavior`, `HandlesSlot0Cast` | `match` | Initializes `fields`, `marks`, `sweep` |
| `on_spawn`, `_cooldown`, `cc_immune` | `OnSpawn`, `CooldownPacket`, `syncCooldownSlots`, `CCImmune` | `match` | CC immune during first 300ms Space windup |
| `_hit`, `_flight` (`362501`), `on_target_death` | `hit`, `HandleFlight`, `OnTargetDeath` | `match` | 7-hit within 2000ms triggers `362107` stun (`2000ms`) + `362403` object |
| `cast`, `gil_field`, `gil_weapon`, `interrupt` | `Cast`, `stepField`, `stepWeapon`, `endSweep`, `Interrupt`, `Update` | `match` | E 10-tick field (`362201`), Space 40 weapons (`362501`), R `0.2*maxHP` shield (`362402`) |

## Cross-package callers/callees audit

- Callers / wiring (`actor.go`): `executeCast` respects `HandlesSlot0Cast()` and `CooldownPacket`; `CCImmune` wired.
- Shared helpers / lifecycle hook order: `f.end`, `cast.begin`, `cast.end` registered in `Arena.Deadlines`.
- Pause/Resume `ShiftAll` & `Deadline` / concurrency (`-race`): verified safe under `-race`.

## Known Python bugs ported faithfully

- `gil_field` (`362201`) hits stealthed enemies inside `144px` via `enemies(self, area=True)`.

## Python-oracle verification

- Verified against `server/domain/actions/gilgamesh_actions.py` in `gilgamesh_parity_test.go` and `TestGoldenDiffAll81M6Tanks` (`10000088_GilgameshActions`).

## Tests added / run

- Added `server-go/internal/domain/tanks/gilgamesh_parity_test.go` (`TestGilgameshSlot0RejectEFieldStealthSpaceWeaponsAndRShield`).
- `cd /opt/project/BangBang_Offline/server-go && gofmt -w internal/domain/tanks/gilgamesh*.go && go test -race -count=1 -run "Test.*Gilgamesh|TestGoldenDiffAll81M6Tanks" ./internal/domain/tanks/...` -> PASS
