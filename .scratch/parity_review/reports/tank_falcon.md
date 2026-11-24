# Parity review: `tank_falcon` (`10000104`)

- **Python Oracle:** `server/domain/actions/falcon_actions.py` (`FalconActions`)
- **Go Implementation:** `server-go/internal/domain/tanks/falcon.go` (`FalconBehavior`)
- **Dedicated E2E Parity Tests:** `server-go/internal/domain/tanks/falcon_parity_test.go`
- **Guideline:** `docs/agents/parity-bug-hunting.md`
- **Date:** 2026-11-24
- **Status:** verified

## Findings

| # | Severity | Area | Python behaviour | Go behaviour | Fix |
|---|---|---|---|---|---|
| 1 | HIGH | `HandlesSlot0Cast`, `syncCooldownSlots`, CDR & `S1572` guard | Rejected slot-0 casts return `[]`; `skill_cooldown(base, slot)` | Missing `HandlesSlot0Cast()` & slot sync; `skillCooldown` missed `slot`; unconditional `emitCD` | Added `HandlesSlot0Cast() bool`, `syncCooldownSlots`, `self.SkillCooldown(a, baseCD, slot)`, and `a.ActiveCaster != self` guard |
| 2 | HIGH | `InverseArmor` on `379113` basic | `damage()` sets `inverse_armor=True` when `basic` and `has_buff(379113)` | `ShootOptions` omitted `InverseArmor` | Added `InverseArmor: self.HasBuff(379113, nowMS)` (`falcon.go:286`) |
| 3 | HIGH | Radar (`379401`) & Explosion stealth AoE | `_radar` & `falcon_explosion` iterate `actors.values()` without `is_area_targetable`, revealing stealthed enemies & clearing traps | `radarPulse` and explosion used `areaEnemyTargets`, missing stealthed enemies | Iterated `ActorsInOrder()` live in `radarPulse` and `OnBulletHit` explosion (`falcon.go:205, 238`) |

## Function map

| Python (`FalconActions`) | Go (`FalconBehavior`) | Status | Notes |
|---|---|---|---|
| `SLOTS`, `__init__` | `falconSlots`, `newFalconBehavior`, `HandlesSlot0Cast` | `match` | Initializes `enhanced`, `precisionCount`, `marks` |
| `on_spawn`, `_cooldown`, `attr_bonus`, `_reload` | `OnSpawn`, `CooldownPacket`, `AttrBonus`, `startReload`, `Update` | `match` | Missing-HP armor/vamp bonus (`5/28`), 1000ms reload when `MP < 10` |
| `_precision`, `on_bullet_hit`, `falcon_explosion` | `precision`, `OnBulletHit`, `OnTargetDeath` | `match` | 4-hit precision (`379113` inverse armor), 4x Space mark detonations (`379321..379324`) |
| `_radar`, `falcon_radar` | `radarPulse`, `queueRadar` | `match` | Reveals stealthed enemies (`379411/379412`) and clears hidden traps every 250ms |
| `cast`, `falcon_dash`, `interrupt` | `Cast`, `Interrupt` | `match` | E dash -> 5 enhanced shots (`379211`) + reload, Space mark, R radar |

## Cross-package callers/callees audit

- Callers / wiring (`actor.go`): `executeCast` respects `HandlesSlot0Cast()` and `CooldownPacket`; `InverseArmor` and `ClearHiddenTraps` wired.
- Shared helpers / lifecycle hook order: `mk.end` registered in `Arena.Deadlines`.
- Pause/Resume `ShiftAll` & `Deadline` / concurrency (`-race`): verified safe under `-race`.

## Known Python bugs ported faithfully

- `radarPulse` clears hidden traps and applies `379411/379412` to stealthed enemies inside `192px`.

## Python-oracle verification

- Verified against `server/domain/actions/falcon_actions.py` in `falcon_parity_test.go` and `TestGoldenDiffAll81M6Tanks` (`10000104_FalconActions`).

## Tests added / run

- Added `server-go/internal/domain/tanks/falcon_parity_test.go` (`TestFalconSlot0RejectPrecisionInverseArmorEDashSpaceMarksAndRRadarStealth`).
- `cd /opt/project/BangBang_Offline/server-go && gofmt -w internal/domain/tanks/falcon*.go && go test -race -count=1 -run "Test.*Falcon|TestGoldenDiffAll81M6Tanks" ./internal/domain/tanks/...` -> PASS
