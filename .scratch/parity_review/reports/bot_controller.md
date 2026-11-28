# Parity review: bot_controller

- Python: `server/domain/bots/bot_ai.py`, `bot_ai01.py`..`bot_ai20.py`, `bot_elite.py`, `bot_policy.py`, `bot_guild_ai.py`
- Go: `server-go/internal/domain/bots/controller.go`, `server-go/internal/domain/bots/profiles.go`, `server-go/internal/domain/bots/profiles_ai01_20.go`, `server-go/internal/domain/bots/guild_ai.go`
- Guideline: `docs/agents/parity-bug-hunting.md` (§3.4 Bot AI & Navigation)
- Date: 2026-11-24
- Recommended Status: `verified`

## Findings

| # | Severity | Area | Python behaviour | Go behaviour | Fix / Status |
|---|---|---|---|---|---|
| 1 | High | `bot_ai.py:1559-1560` IronMan `AimBotChannel` | `_native_combat` calls `actor.aim_bot_channel(dest, now)` every tick while `actor.channel` is active for `10000001`. | `controller.go` asserts `botChannelAimer` (`AimBotChannel(*arena.Arena, *arena.TankActor, geometry.IntPoint, int64)`) on `actor.Behavior` when `actor.HasBuff(363301, nowMS)` and calls `aimer.AimBotChannel(...)`. | Fixed/Verified via `TestIronManAimBotChannelViaControllerTick`. |
| 2 | Medium | `bot_ai01.py`..`bot_ai20.py` per-tank helpers & choices | Each `bot_ai01..20.py` defines tank-specific `observation`, `can_recover`, `adjust_goal`, `structure_choices`, `support_choices`, `choices`, `recast`, `basic_range`, `desired_range`, and geometric helpers (`aiDashPoint`, `aiFieldPoint`, `aiTurretPoint`, `aiJumpPoint`, `aiMobility`, `aiWallPoint`, `aiSafeChuE`, `aiHookAim`, `aiFalconReloadDash`, `aiPlacement`, `aiRescuePortal`, `aiAttachDirection`, `aiHookPoint`, `aiCopyChoice`). | Ported all 20 modules into `profiles_ai01_20.go` (`AIObserveContact`, `AICanRecover`, `AIAdjustGoal`, `AIStructureChoices`, `AISupportChoices`, `AICombatChoices`, plus all geometric helpers) and wired into `profiles.go` and `controller.go`. | Fixed/Verified via `TestProfileAI01To20HelpersAndChoices`. |
| 3 | Medium | `bot_ai.py:1561-1569` general channel dest steering | Sets `actor.channel['dest'] = dest` for channeling tanks outside `bot_ai04/06/07/09/10` and `10000001`/`10000109`. | `controller.go` steers general channeling tanks outside `ProfileAI04/06/07/09/10` and `10000001`/`10000109` via `actor.Behavior.HandleInput(..., MsgCBattleAim, encodeAimInput(...), nowMS)` and skips steering on `10000109` (`TimeHunter`). | Fixed/Verified via `TestChannelAimSteeringGeneralAndExcluded`. |
| 4 | Medium | `bot_guild_ai.py` (`busy`, `decide`) | Guild battle AI (`bot_guild_ai.py`) evaluates `busy()` and active guild skill groups `1100`, `1500`, `1800`, `2600`, `3100`, `3300` on delayed observations. | Ported `GuildBusy` and `GuildDecide` into `guild_ai.go` using `apd.Decimal` thresholds (`.80`, `.72`), `arena.GuildNearby`, `IsRecastSlot` (`AI05..19`), and `Perform(..., 4, ...)` wired in `Controller.Tick`. | Fixed/Verified via `TestGuildAIBusyAndDecide`. |
| 5 | Low | `sort.Slice` determinism & `pycompat.Round` | Python `sort()` / `sorted()` is Timsort (stable) and `round()` is banker's rounding. | All sorting in `server-go/internal/domain/bots/` uses `sort.SliceStable` and rounding uses `pycompat.Round`. | Verified clean. |
| 6 | Low | `parity_audit_test.go:149` compile error | `TestDelayedObservationGenerationResetAndShiftAll` referenced undefined `protocol.MsgSBattleSceneUpdate`. | Replaced with explicit check that no combat/spawn/cooldown/beam-aim packets (`MsgSBattleSpawnObj`, `MsgSBattleCooldown`, `MsgSBattleBeamAim`) are emitted before `NoticeAt` matures. | Fixed in `parity_audit_test.go`. |
| 7 | High | `bot_elite.py:1103` Local legacy map delegation | On `LOCAL_LEGACY_MAPS` (1, 4, 17, 18, 19, 20, 21, 34, 35, 36), when mature non-barrier enemy is within 960px, Python switches to `legacy_contact` micro-policy, delegating to `legacyDecide` with `eliteAim`. | `controller.go` implemented `localLegacyMap` check in `eliteDecide`, sets `brain.EliteMicroPolicy = "legacy_contact"`, and runs `c.legacyDecide` with `eliteAim`. | Fixed/Verified via `TestEliteTargetSelectionAndLegacyContactParity`. |
| 8 | High | `bot_elite.py:select_target` & `_target_score` | Target selection includes sticky target window (650ms, -85 bonus), soft guard (+360), focus target (-240), low HP <= 0.23 (-140), CC continuation (-90), ally peel weighting (-250*(1-ratio)), skirmisher range bonus (-45), friends focus (-30*min(3, count)). | `controller.go` ported exact Python formula into `selectEliteTarget`, managing `EliteTargetUntil` deadline registered with `Arena.DeadlineRegistry`. | Fixed/Verified via `TestEliteTargetSelectionAndLegacyContactParity`. |
| 9 | Medium | `bot_ai.py:living_allies` Map object exclusion | Python excludes map objects (`npc_template` or `is_map_object`) from living ally walking obstacles. | `controller.go` added `!other.IsMapObject` in `livingAllyPositions` and `nearbyAllies`. | Fixed clean. |
| 10 | Medium | `bot_ai.py:638` Pea photosynthesis immediate cancel | Pea Shooter (`10000033`) immediately cancels photosynthesis on step start via `_activity(now)` on `SetMotion`. | `controller.go` calls `actor.Behavior.Update(a, actor, nowMS)` synchronously on `10000033` immediately following `actor.SetMotion`. | Fixed/Verified in `TestEliteTargetSelectionAndLegacyContactParity`. |
| 11 | High | `bot_teamwork.py:1331-1386` PK objective squads & formation | In `_pk_plan`, when no nearby fight, bots assign 1-2 bots to public objectives on Maps 18 (Totem), 21 (Energy Tower), and 1 (Maya Quest). Remaining `available` bots form the combat group. | `teamwork.go` ported objective squad picking and scoping into `td.planPK`, wire `SetMayaQuest`, and pass `nowMS`. | Fixed clean. |

## Function map

| Python | Go | Status | Notes |
|---|---|---|---|
| `bot_ai.tick` | `Controller.Tick` | match | Checks `a.Finished`, calls `syncDeadlineShift()`, runs `TickHeldFire`, `tickRobo`, `Observe`/`ObserveElite`/`ObserveBullets`/`ObserveHazardsWithPrior`, `legacyDecide`/`eliteDecide`, `GuildDecide`, `legacyEvade`/`eliteEvade`, and `walk`. |
| `bot_ai.observe` / `bot_elite.observe` | `Controller.Observe` / `ObserveElite` | match | Delayed observation (`180+RNG.Intn(171)` ms), stealth/bush/obstacle filtering, `BaseMapSet` turret rect, `AIObserveContact` per-tank flags, dual-immunity (`EliteGuarded`), and `ProjectileGuardMS`. |
| `bot_ai.observe_bullets` | `Controller.ObserveBullets` | match | Captures active enemy projectiles within 960px with velocity vector and `ObservedAt` deadline. |
| `bot_ai.decide` / `bot_elite.decide` | `Controller.legacyDecide` / `eliteDecide` | match | Reads mature contacts, calls `TeamDirector.Orders`, `SpacingRange`, `PrepareEngagement`, `AIAdjustGoal`, `executeNativeCombat`, and `PrepareHeldFire`. |
| `bot_ai._native_combat` | `Controller.executeNativeCombat` | match | Steers `10000001` (`AimBotChannel`), `bot_ai05/07/08`, general channel tanks (`MsgCBattleAim`), skips `10000109`; runs `SupportChoices`, `blockedAttackSkillChoices`, `HoldSuppressed`, `StructureChoicesWithContext`, `CombatChoices`, and basic attack `Perform`. |
| `bot_ai.evade` / `bot_elite.evade` | `Controller.legacyEvade` / `eliteEvade` | match | Uses `ProjectileRisk` (8 compass directions, 96px step) and `EvadeHazards`. |
| `bot_ai.walk` / `perform` / `aim` | `Controller.walk` / `Perform` / `Aim` / `BasicAim` | match | `pycompat.Round`, `a.RNG.Float64()` (`MT19937`) lead/jitter, `BasicTargetOpen`, `IsRecastSlot`. |
| `bot_ai.decide_robo` | `Controller.tickRobo` | match | Drives robo NPC actors with delayed `NoticeAt` and `Perform`. |
| `bot_policy.policy_for` | `Controller.PolicyFor` | match | Per-camp override + default `PolicyLegacy` / `PolicyElite`. |
| `bot_guild_ai.busy` / `decide` | `GuildBusy` / `GuildDecide` | match | Ported in `guild_ai.go` and wired in `Controller.Tick`. |
| `bot_ai01`..`bot_ai20` | `profiles.go` + `profiles_ai01_20.go` | match | All 20 modules (`observation`, `can_recover`, `adjust_goal`, `structure_choices`, `support_choices`, `choices`, `recast`, `basic_range`, `desired_range`, and geometric helpers) ported and wired. |

## Cross-package callers/callees audit

- **Production callers**:
  - `server-go/internal/app/battle/shared.go` and `server-go/internal/app/battle/manager.go` construct `bots.NewController(ar, ...)` and wire `ar.SetTickHook(ctrl.Tick)`.
  - `IronManBehavior.AimBotChannel` (`server-go/internal/domain/tanks/ironman.go:198`) is called by `Controller.executeNativeCombat` via `botChannelAimer`.
  - `arena.GuildNearby` (`server-go/internal/domain/arena/guild_combat.go:328`) is called by `GuildDecide` (`guild_ai.go`).
- **Deadlines & `ShiftAll` safety**:
  - `NewController` registers `shiftAnchor`, `TeamDirector.camps[1..2].PlanAt`/`OrderUntil`.
  - `ensureBrain` registers `NoticeAt`, `RepathAt`, `AvoidUntil`, `RepairCheck`, `EliteRetreatUntil`, `LastObsAt`, `FirePlan.ObservedAt`, `FirePlan.Contact.ObservedAt`.
  - `syncDeadlineShift()` shifts all slice-embedded deadlines (`Observations`, `Bullets`, `Hazards`, `FirePlan.Contacts`, `TeamPlan.Contacts`, `TeamPlan.Orders[i].FocusObservedAt`) by `c.shiftAnchor.AtMS - c.lastAnchorMS` using `Deadline.Shift` (which guards `math.MaxInt64`).
  - `Generation` change on respawn resets `Brain` memory and schedules `NoticeAt = nowMS + 250`.
- **RNG & Determinism**:
  - `a.RNG` (`pycompat.MT19937`) is used for `NoticeAt` jitter, `Aim` / `BasicAim` lead and error, and `assignGroupFocus` tie-breaking. Zero `math.Round` or `sort.Slice` calls remain.

## Known Python bugs ported faithfully

- `bot_ai.py:1559-1560` calls `aim_bot_channel` directly on IronMan rather than `MsgCBattleAim`; Go mirrors this via `botChannelAimer.AimBotChannel` emitting `MsgSBattleBeamAim` (`1603`).
- `bot_ai.py:424` / `bot_elite.py` delayed observation samples *after* deciding on old `mature` contacts on the `NoticeAt` tick, so a bot never reacts to brand-new sightings on the same tick.
- `bot_elite.py` `ObserveElite` sets `EliteGuarded = true` only when *both* physical and energy immunity buffs are active (physical-only immunity such as `332205` does not trigger `EliteGuarded`).
- `bot_guild_ai.py:107-109` invokes `perform(..., 4, pos, 0, now)` only after `busy()` clears `ForcedUntil`, dash/ritual/hostage states, and `bot_ai05..19` recast windows.

## Python-oracle verification

- Verified `TestBotAndPKGoldenDiff` (deterministic golden diff against Python `MT19937` + PK rules) and `TestController4v4LegacyVsEliteM2` (full 4v4 Legacy vs Elite match simulation).
- Verified `TestIronManAimBotChannelViaControllerTick` (IronMan bot casts Space `363301` and emits `MsgSBattleBeamAim` `1603` with exact 8-byte little-endian payload prefix matching `struct.pack('<Ihh', ...)`).
- Verified `TestDelayedObservationGenerationResetAndShiftAll` (delayed `NoticeAt` gating, `ObserveElite` physical-only `332205` vs `351401` reflect, `ShiftAll(5000)`, and `Generation` respawn reset).
- Verified `TestGuildAIBusyAndDecide`, `TestChannelAimSteeringGeneralAndExcluded`, and `TestProfileAI01To20HelpersAndChoices` in `server-go/internal/domain/bots/controller_ai_test.go`.
- Verified `TestEliteTargetSelectionAndLegacyContactParity` in `server-go/internal/domain/bots/parity_audit_test.go`.

## Tests added / run

- Added `server-go/internal/domain/bots/controller_ai_test.go` (`TestGuildAIBusyAndDecide`, `TestChannelAimSteeringGeneralAndExcluded`, `TestProfileAI01To20HelpersAndChoices`).
- Added `server-go/internal/domain/bots/export_test.go` to cleanly export whitebox test helpers (`BrainOfOrDefault`, `WalkForTest`, `SelectEliteTargetForTest`).
- Appended `TestEliteTargetSelectionAndLegacyContactParity` in `server-go/internal/domain/bots/parity_audit_test.go`.
- Ran `gofmt -w` on all modified files in `server-go/internal/domain/bots/`.
- Ran `cd server-go && go test -race -v ./internal/domain/bots/...` (all 20 test cases pass clean in ~87s with `-race`).
