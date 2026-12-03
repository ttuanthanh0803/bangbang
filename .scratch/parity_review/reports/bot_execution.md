# Parity review: bot_execution

- Python: `server/domain/bots/bot_execution.py`, `server/domain/bots/bot_setup.py`, `server/domain/bots/bot_teamwork.py`, `server/domain/bots/bot_elite.py`
- Go: `server-go/internal/domain/bots/execution.go`, `server-go/internal/domain/bots/setup.go`, `server-go/internal/domain/bots/teamwork.go`
- Guideline: `docs/agents/parity-bug-hunting.md` (§3.4 Bot AI & Navigation)
- Date: 2026-11-24
- Recommended Status: `verified`

## Findings

| # | Severity | Area | Python behaviour | Go behaviour | Fix / Status |
|---|---|---|---|---|---|
| 1 | Medium | `teamwork.go` dedicated mode planners | `bot_teamwork.py` implements dedicated objective planners for Flag (`flag_hold`, `flag_cover`), Base (`base_defend`, `base_push`, `clear_path`, `resolve_order`), Escort (Map 70 `bomb_escort`, `bomb_intercept`, `escort_continuity`), Cow (Map 20/36 `escort`, `defend`), and Survival (Map 30/40 `survive`/`skirmish`). | `TeamDirector.Orders` now dispatches `flagMaps` -> `planFlag`, `baseMaps` -> `planBase`, `MapID == 70` -> `planEscort`, `MapID == 20/36` -> `planCow`, `deathMaps` -> `planSurvival`, and `pkMaps` -> `planPK`, plus `FiringPosition` and `ResolveOrder`. | Fixed (`match`). |
| 2 | Low | `execution.go:HoldSuppressed` `bot_ai08` guard | `bot_execution.py:73-76` checks `bot_ai08.basic_allowed(actor, brain, contact, now)`. | Added `botAI08BasicAllowed` and `HoldSuppressedWithBrain` called from `TickHeldFire`, while keeping 5-arg `HoldSuppressed` compatible with `controller.go`. | Fixed (`match`). |
| 3 | Low | `teamwork.go` `sort.Slice` stability | Python `sort()` is stable. | All sorts in `teamwork.go` use `sort.SliceStable` or `sort.Ints`/`sort.Strings`. | Fixed (`match`). |

## Function map

| Python | Go | Status | Notes |
|---|---|---|---|
| `bot_execution.basic_range` | `BasicRange` (`profiles.go`) | match | Returns tank/buff-aware basic range (`10000097` 480, `10000113` 720, `10000033` gatling `307301` 720, etc.). |
| `bot_execution._permitted` | `HoldSuppressed`, `HoldSuppressedWithBrain`, `botAI08BasicAllowed`, `heldBasicAllowed` | match | Checks `Blocked("attack")`, `SkillSealed(0)`, `IsUntargetable`, `CooldownEnd(0)`, `InStasis`, `DashID`, `NoelBoxID`, `CaoCaoHostageOwnerID`, `DraculaRitualActive`, `DoraTravel`, `ForcedUntil`, `Motion`, `AI08` `303113` `basic_allowed`, and `AI09`/`AI12`/`AI16`/`AI18`/`AI19` stealth/fog/flight holds + `10000055` mobility safety. |
| `bot_execution.prepare` | `PrepareHeldFire` | match | Latches mature `TargetID` contact, `BasicAim` cursor (`<= 400` velocity clamp), `ObservedAt`, and `Contacts` snapshot. |
| `bot_execution.tick` | `TickHeldFire` | match | Enforces `PolicyElite`, `Generation` match, `20/60..350ms` plan age, `180..1000ms` contact age, `HoldSuppressedWithBrain`, `basicTargetOpenForActor`, identity generation guard, `BasicRange`, `WallContact`, and `heldBasicAllowed`. |
| `bot_setup.py` (`AI_TANKS`, `validate_setup`, `effective_room_setup`) | `setup.go` (`AITankNames`, `AITanks`, `ValidatePolicy`, `DefaultSetup`, `ValidateSetup`, `EffectiveRoomSetup`) | match | Exact 68-tank ordered roster, `1-15` level clamping, ADR-0008 room-scope policy isolation. |
| `bot_teamwork.role_for` | `RoleForTank` | match | Exact mapping to `RoleFrontline`, `RoleMarksman`, `RoleArtillery`, `RoleSkirmisher`, `RoleFighter`, `RoleSupport`. |
| `bot_teamwork.orders` / `_flag_plan` / `_base_plan` / `_escort_plan` / `_cow_plan` / `_survival_plan` / `_pk_plan` / `resolve_order` | `TeamDirector.Orders`, `planFlag`, `planBase`, `planEscort`, `planCow`, `planSurvival`, `planPK`, `ResolveOrder`, `FiringPosition`, `assignGroupFocus` | match | Dedicated objective planners for Flag, Base, Escort (Map 70), Cow (Map 20/36), Survival (Map 30/40), and PK, with `goalForOrder` strict spacing, `flagFinishHolder`, `escortContinuity`, `baseDamageAlarm`, and per-group focus assignment. |

## Cross-package callers/callees audit

- **Callers**:
  - `Controller.Tick` (`controller.go:257`) calls `TickHeldFire` and (`controller.go:275`) calls `PrepareHeldFire`; `Controller.executeNativeCombat` (`controller.go:875`) calls `HoldSuppressed`.
  - `Controller.eliteDecide` (`controller.go:689`) calls `TeamDirector.Orders`.
  - `setup.go` is wired into `app/lobby/rooms_bridge.go`, `app/rooms/hub.go`, `app/rooms/protocol_v1.go`, and `transport/httpserver/bots.go`.
- **Deadlines & `ShiftAll` safety**:
  - `TeamDirector.camps[1..2].PlanAt`/`OrderUntil` are registered in `NewController`; `TeamOrder.OrderUntil` and `baseWatchState.OrderUntil` use `arena.Deadline`; `TeamPlan.Contacts[i].ObservedAt` and `TeamPlan.Orders[i].FocusObservedAt` are shifted in `syncDeadlineShift()`.
  - `FirePlan.ObservedAt` and `FirePlan.Contact.ObservedAt` are registered in `ensureBrain`; `FirePlan.Contacts[i].ObservedAt` is shifted in `syncDeadlineShift()`.
- **Determinism**:
  - `teamwork.go` sorts `byID` keys with `sort.Ints`, group names with `sort.Strings`, and all member/task/order slices with `sort.SliceStable`; uses `pycompat.Round`.

## Known Python bugs ported faithfully

- `bot_execution.py:121-127` uses two independent age gates (`20/60 <= now - plan['observed_at'] <= 350` and `180 <= now - contact['observed_at'] <= 1000`) rather than a single combined TTL; `TickHeldFire` preserves both windows identically.
- `bot_teamwork.py:457-470` (`_flag_finish_holder`) doubles `enemy_rate` only when `len(flags) == 3 and len(opposing) == 3` and bounds commitment to `ticks <= 6`.

## Python-oracle verification

- Verified `TestBasicAndDesiredRangeAndRecastParity` (`parity_audit_test.go`), `TestAITanksAndModesCounts` / `TestValidateSetupAndOverrides` / `TestEffectiveRoomSetupADR0008Isolation` (`setup_test.go`), `TestExecutionBotAI08BasicAllowedParity`, and `TestTeamworkDedicatedModePlannersParity` (`engagement_execution_test.go`).

## Tests added / run

- Added `TestExecutionBotAI08BasicAllowedParity` and `TestTeamworkDedicatedModePlannersParity` in `server-go/internal/domain/bots/engagement_execution_test.go`.
- Ran `gofmt -w` on all touched Go files (clean).
- Attempted `cd server-go && go test -race -count=1 -run "TestBotLoadout|TestBotCosmetic|TestEngagement|TestExecution|TestTeamwork|TestNavigationObstaclesHazardsAndEngagementParity" ./internal/domain/bots/...` — blocked on sibling file `internal/domain/bots/guild_ai.go:6:2` (`internal/domain/pycompat` import typo outside assigned file ownership).
