# Parity review: `tank_chudu` (`10000112`)

- **Python Oracle:** `server/domain/actions/chudu_actions.py` (`ChuDuActions`)
- **Go Implementation:** `server-go/internal/domain/tanks/chudu.go` (`ChuDuBehavior`)
- **Dedicated E2E Parity Tests:** `server-go/internal/domain/tanks/chudu_parity_test.go`
- **Guideline:** `docs/agents/parity-bug-hunting.md`
- **Date:** 2026-11-24
- **Status:** verified

## Findings

| # | Severity | Area | Python behaviour | Go behaviour | Fix |
|---|---|---|---|---|---|
| 1 | HIGH | `HandlesSlot0Cast` & `IsReady` | Rejected slot-0 casts return `[]`; `ready` blocks actions | Missing `HandlesSlot0Cast()` and `IsReady()` | Added `HandlesSlot0Cast() bool` and `IsReady() bool` (`chudu.go:72-75`) |
| 2 | HIGH | `syncESlot`, CDR & `S1572` guard | `skill_cooldown(base, slot)` applies slot-aware CDR; single `S1572` on cast | Missing `syncESlot`; `skillCooldown(a, baseCD)` bypassed `slot`; unconditional `emitCD` | Added `syncESlot`, `syncCooldownSlots`, `self.SkillCooldown(a, baseCD, slot)`, and `a.ActiveCaster != self` guard |
| 3 | MEDIUM | `DamageOptions.SourceGeneration` | `hurt` passes `generation` for generation-safe credit/lifesteal | `hurt` omitted `SourceGeneration` and `HasSourceGen` | Added `SourceGeneration: gen, HasSourceGen: true` (`chudu.go:419-420`) |

## Function map

| Python (`ChuDuActions`) | Go (`ChuDuBehavior`) | Status | Notes |
|---|---|---|---|
| `SLOTS`, `__init__` | `chuDuSlots`, `newChuDuBehavior`, `HandlesSlot0Cast`, `IsReady` | `match` | Initializes `eCount: 3`, `marks`, `orbs`, `rewarded` |
| `on_spawn`, `_resource`, `update` | `OnSpawn`, `addMP`, `queueRegen`, `Update` | `match` | MP regen ticks, E charge regen `8000ms` with CDR, silence check |
| `_burn`, `chu_dot`, `chu_spread`, `_reward` | `burn`, `queueDot`, `reward`, `OnTargetDeath`, `OnBulletHit` | `match` | Bounded contagion chain, 2.5% missing-HP DoT, kill/assist CD & MP reward |
| `_flight` (`388201`), `_new_orb`, `_explode_orb` | `HandleFlight`, `spawnOrb`, `explodeOrb`, `queueGround` | `match` | Fire orb spawn/ignite/explode + 3x ground DoT + E charge 25% refund |
| `cast`, `chu_ready`, `chu_beam`, `chu_cost`, `handle(514)` | `Cast`, `queueBeam`, `queueCost`, `HandleInput`, `Interrupt`, `endChannel` | `match` | Space 100ms ready -> warning+blast; R 300ms ready -> steered channel beam |

## Cross-package callers/callees audit

- Callers / wiring (`actor.go`): `executeCast` respects `HandlesSlot0Cast()` and `CooldownPacket`; `HandleInput` handles `C514` aim steering during R channel.
- Shared helpers / lifecycle hook order: `eNextCharge` and `mark.end` registered in `Arena.Deadlines`.
- Pause/Resume `ShiftAll` & `Deadline` / concurrency (`-race`): verified safe under `-race`.

## Known Python bugs ported faithfully

- `endChannel` emits both `S1579` (`changed=true`) and `S1572` (`changed=false`) matching Python.

## Python-oracle verification

- Verified against `server/domain/actions/chudu_actions.py` in `chudu_parity_test.go` and `TestGoldenDiffAll81M6Tanks` (`10000112_ChuDuActions`).

## Tests added / run

- Added `server-go/internal/domain/tanks/chudu_parity_test.go` (`TestChuDuSlot0RejectEBurnOrbsSpaceAndRChannel`).
- `cd /opt/project/BangBang_Offline/server-go && gofmt -w internal/domain/tanks/chudu*.go && go test -race -count=1 -run "Test.*ChuDu|TestGoldenDiffAll81M6Tanks" ./internal/domain/tanks/...` -> PASS
