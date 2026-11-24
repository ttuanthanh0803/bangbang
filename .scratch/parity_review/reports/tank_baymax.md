# Parity review: `tank_baymax` (`10000073`)

- **Python Oracle:** `server/domain/actions/baymax_actions.py` (`BaymaxActions`)
- **Go Implementation:** `server-go/internal/domain/tanks/baymax.go` (`BaymaxBehavior`)
- **Dedicated E2E Parity Tests:** `server-go/internal/domain/tanks/baymax_parity_test.go`
- **Guideline:** `docs/agents/parity-bug-hunting.md`
- **Date:** 2026-11-24
- **Status:** verified

## Findings

| # | Severity | Area | Python behaviour | Go behaviour | Fix |
|---|---|---|---|---|---|
| 1 | HIGH | `IsReady` & `Cast` parity | `BaymaxBehavior` exposes `IsReady()` for Space windup/dash checks (`ready != nil || dash != nil`), `HandlesSlot0Cast() == true`, `CooldownPacket`, `SetBorrowedMode`, and `ShiftDeadlines` | Verified `baymax.go` implements all lifecycle hooks, Space windup/dash state, R tether, and E bomb charges | Verified in `baymax_parity_test.go` (`TestBaymax*`) under `-race`; fixed test calls to `b.Behavior.(interface{ IsReady() bool }).IsReady()` in `baymax_parity_test.go` |

## Function map

| Python (`BaymaxActions`) | Go (`BaymaxBehavior`) | Status | Notes |
|---|---|---|---|
| `SLOTS`, `__init__` | `NewBaymaxBehavior`, `HandlesSlot0Cast`, `IsReady`, `SetBorrowedMode` | `match` | Initializes E bomb charges, Space windup/dash, R tether, and form timer |
| `on_spawn` / `_event('baymax_mp')` | `OnSpawn`, `stepMP`, `AddResource`, `resource` | `match` | Initializes MP regen ticks and cooldown slots (`syncESlot`, `syncLinkSlot`) |
| `update` / `ShiftDeadlines` | `Update`, `ShiftDeadlines`, `ReduceENextCharge` | `match` | Advances charge regen, shifts all active deadlines on `Arena.ShiftAll` |
| `_cooldown` | `CooldownPacket`, `emitCD`, `emitLinkSlot` | `match` | Emits `S1572` for slots `0/1/2/10` with charges and next-charge timestamps |
| `cast` (0/1/2/10) | `Cast`, `HandleFlight`, `arrive`, `stepForm`, `stepLink`, `stepDash` | `match` | Basic attack, E bomb AoE/stealth/refund, Space windup+dash+guard+push, R tether+emergency |
| `interrupt` / `on_target_death` | `Interrupt`, `OnTargetDeath`, `superBlocked`, `Blocked`, `SpeedOverride` | `match` | Interrupts Space windup/dash cleanly, emits `S1554`/`S1583`, cleans up guard & tether |

## Cross-package callers/callees audit

- Callers / wiring (`actor.go`, `bots/`, `packets.go`): `TankActor.executeCast` respects `HandlesSlot0Cast()`, `ImmediatePositions` handles mid-dash target death (`S1554` + `S1583`), `TeamSpaceCooldowns` forwards Space cooldown.
- Shared helpers / lifecycle hook order: `SetBorrowedMode` gates Kakashi borrowed E execution; `CooldownPacket` emits consistent `S1572`.
- Pause/Resume `ShiftAll` & `Deadline` / concurrency (`-race`): `ShiftDeadlines` shifts Baymax deadlines alongside `Arena.pending`.

## Known Python bugs ported faithfully

- Preserves exact charge/cooldown and R tether cancellation semantics across stun, death, respawn, and emergency trigger.

## Python-oracle verification

- Verified against `server/domain/actions/baymax_actions.py` across 5 dedicated E2E parity test functions in `server-go/internal/domain/tanks/baymax_parity_test.go` plus `TestGoldenDiffAll81M6Tanks` (`10000073_BaymaxActions`).

## Tests added / run

- `server-go/internal/domain/tanks/baymax_parity_test.go`:
  - `TestBaymaxSpawnCooldownsMPAndSlot0StealthReject`
  - `TestBaymaxEBombChargesCDRFlightStealthAoEAndRefund`
  - `TestBaymaxSpaceWindupDashFormShieldsPushAndInterrupt`
  - `TestBaymaxRTetherCancelInStunDeathRespawnAndEmergency`
  - `TestBaymaxShiftAllAndBorrowedMode`
- Command run after final edit:
  - `cd /opt/project/BangBang_Offline/server-go && gofmt -w internal/domain/tanks/{aquaman,athena,baymax,kakashi}*.go && go test -race -count=1 -run "Test.*Aquaman|Test.*Athena|Test.*Baymax|Test.*Kakashi|TestGoldenDiffAll81M6Tanks" ./internal/domain/tanks/...` -> PASS (for `Aquaman`, `Athena`, `Baymax`, `Kakashi`, and all 81 `TestGoldenDiffAll81M6Tanks`)
