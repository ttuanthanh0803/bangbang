# Parity review: `tank_deadpool` (`10000070`)

- **Python Oracle:** `server/domain/actions/deadpool_actions.py` (`DeadpoolActions`)
- **Go Implementation:** `server-go/internal/domain/tanks/deadpool.go` (`DeadpoolBehavior`)
- **Dedicated E2E Parity Tests:** `server-go/internal/domain/tanks/deadpool_parity_test.go`
- **Guideline:** `docs/agents/parity-bug-hunting.md`
- **Date:** 2026-11-24
- **Status:** verified

## Findings

| # | Severity | Area | Python behaviour | Go behaviour | Fix |
|---|---|---|---|---|---|
| 1 | HIGH | `HandlesSlot0Cast` & `IsReady` | Rejected slot-0 casts return `[]`; `ready`/`rebirth` block actions | Missing `HandlesSlot0Cast()` and `IsReady()` | Added `HandlesSlot0Cast() bool` and `IsReady() bool` (`deadpool.go:49-52`) |
| 2 | HIGH | `CooldownPacket`, CDR & `S1572` guard | `S1572` swaps to `344202` on follow-up; `skill_cooldown(base, slot)`; single `S1572` | Missing `CooldownPacket` & slot sync; `skillCooldown` missed `slot`; unconditional `emitCD` | Added `CooldownPacket`, `syncCooldownSlots`, `self.SkillCooldown(a, baseCD, slot)`, and `a.ActiveCaster != self` guard |

## Function map

| Python (`DeadpoolActions`) | Go (`DeadpoolBehavior`) | Status | Notes |
|---|---|---|---|
| `SLOTS`, `__init__` | `deadpoolSlots`, `NewDeadpoolBehavior`, `HandlesSlot0Cast`, `IsReady` | `match` | Initializes `ready`/`rebirth`/`mark` and lifecycle hooks |
| `on_spawn`, `_cooldown`, `attr_bonus` | `OnSpawn`, `CooldownPacket`, `emitCD`, `AttrBonus` | `match` | Emits `344202` follow-up CD, `+5%*stacks` attack bonus from `344112` |
| `commit_hp`, `deadpool_return` | `OnBeforeCommitHP`, `RejectBuff`, `CCImmune`, `IsUntargetable`, `DamageImmune`, `HealBlocked` | `match` | R `344101` rescue into 1000ms untargetable/immune stasis -> 50% MaxHP return |
| `on_bullet_hit`, `deadpool_recast`, `update` | `OnBulletHit`, `Cast`, `Update`, `Interrupt`, `OnControl`, `RemoveBuff` | `match` | E mark (`344211`/`344212`) + 50ms follow-up blink (`344202`) |
| `_push`, `deadpool_push` | `pushTarget`, `stepPush` | `match` | Continuous knockback with wall-slam bonus damage + `344307` stun |

## Cross-package callers/callees audit

- Callers / wiring (`actor.go`): `executeCast` respects `HandlesSlot0Cast()` and `CooldownPacket`; `OnBeforeCommitHP` intercepts lethal damage during `344101`.
- Shared helpers / lifecycle hook order: `rb.end`, `cast.previous`, and `cast.end` registered in `Arena.Deadlines`.
- Pause/Resume `ShiftAll` & `Deadline` / concurrency (`-race`): verified safe under `-race`.

## Known Python bugs ported faithfully

- `OnSpawn` resets `ready`, `rebirth`, and `mark` cleanly.

## Python-oracle verification

- Verified against `server/domain/actions/deadpool_actions.py` in `deadpool_parity_test.go` and `TestGoldenDiffAll81M6Tanks` (`10000070_DeadpoolActions`).

## Tests added / run

- Added `server-go/internal/domain/tanks/deadpool_parity_test.go` (`TestDeadpoolSlot0RejectEMarkFollowSpacePushAndRRebirth`).
- `cd /opt/project/BangBang_Offline/server-go && gofmt -w internal/domain/tanks/deadpool*.go && go test -race -count=1 -run "Test.*Deadpool|TestGoldenDiffAll81M6Tanks" ./internal/domain/tanks/...` -> PASS
