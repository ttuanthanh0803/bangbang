# Parity review: `tank_darkknight` (`10000030`)

- **Python Oracle:** `server/domain/actions/darkknight_actions.py` (`DarkKnightActions`)
- **Go Implementation:** `server-go/internal/domain/tanks/darkknight.go` (`DarkKnightBehavior`)
- **Dedicated E2E Parity Tests:** `server-go/internal/domain/tanks/darkknight_parity_test.go`
- **Guideline:** `docs/agents/parity-bug-hunting.md`
- **Date:** 2026-11-24
- **Status:** verified

## Findings

| # | Severity | Area | Python behaviour | Go behaviour | Fix |
|---|---|---|---|---|---|
| 1 | HIGH | `HandlesSlot0Cast` & `IsReady` | Rejected slot-0 casts return `[]`; `channel` active state | Missing `HandlesSlot0Cast()` and `IsReady()` | Added `HandlesSlot0Cast() bool` and `IsReady() bool` (`darkknight.go:49-53`) |
| 2 | HIGH | `CooldownPacket`, CDR & `S1572` guard | `skill_cooldown(base, slot)` applies slot-aware CDR; single `S1572` | Missing `CooldownPacket` & `OnSpawn` slot sync; `skillCooldown` missed `slot`; unconditional `emitCD` | Added `CooldownPacket`, `OnSpawn`, `self.SkillCooldown(a, baseCD, slot)`, and `a.ActiveCaster != self` guard |
| 3 | HIGH | Space (`305301`) cone filter | `enemies(self, area=True)` hits stealthed enemies; skips `npc_template in (20006, 20017)` | `coneEnemyTargets` skipped stealthed enemies and checked `tgt.TankID` instead of `tgt.NPCTemplateID` | Iterated `a.ActorsInOrder()` live checking `NPCTemplateID` and `geometry.InCone` (`darkknight.go:295`) |

## Function map

| Python (`DarkKnightActions`) | Go (`DarkKnightBehavior`) | Status | Notes |
|---|---|---|---|
| `SLOTS`, `__init__` | `darkKnightSlots`, `NewDarkKnightBehavior`, `HandlesSlot0Cast`, `IsReady` | `match` | Initializes `poisons` map and lifecycle hooks |
| `attr_bonus`, `_deal` | `AttrBonus`, `dealWithPen` | `match` | 0.25 armor penetration snapshot on `305201` / active hit |
| `is_untargetable`, `remove_buff`, `on_damage` | `IsUntargetable`, `RemoveBuff`, `OnDamage`, `stepWarning` | `match` | Ending-based E stealth (`305202`) -> 8000ms CDR on exit + 4x 1000ms warning ticks |
| `_poison`, `dark_poison` | `poison`, `stepPoison` | `match` | Versioned 1-3 stack poison (`305100..305102`) + `305112` heal-cut |
| `cast`, `_flight`, `interrupt`, `on_control` | `Cast`, `HandleFlight`, `Interrupt`, `OnControl`, `stepDart`, `stepSpaceTick` | `match` | 1.5x speed basic, Space cone + backstep dash + 5x DoT, R 5-dart channel |

## Cross-package callers/callees audit

- Callers / wiring (`actor.go`): `executeCast` respects `HandlesSlot0Cast()` and `CooldownPacket`; `IsUntargetable` and `AttrBonus(34)` wired.
- Shared helpers / lifecycle hook order: `dot.end` and `ch.end` registered in `Arena.Deadlines` and shifted by `ShiftAll`.
- Pause/Resume `ShiftAll` & `Deadline` / concurrency (`-race`): verified safe under `-race`.

## Known Python bugs ported faithfully

- Space cone hits stealthed targets inside `[240px, 90°]`, skipping only `NPCTemplateID in (20006, 20017)`.

## Python-oracle verification

- Verified against `server/domain/actions/darkknight_actions.py` in `darkknight_parity_test.go` and `TestGoldenDiffAll81M6Tanks` (`10000030_DarkKnightActions`).

## Tests added / run

- Added `server-go/internal/domain/tanks/darkknight_parity_test.go` (`TestDarkKnightSlot0RejectStealthCDRPoisonSpaceStealthAndRChannel`).
- `cd /opt/project/BangBang_Offline/server-go && gofmt -w internal/domain/tanks/darkknight*.go && go test -race -count=1 -run "Test.*DarkKnight|TestGoldenDiffAll81M6Tanks" ./internal/domain/tanks/...` -> PASS
