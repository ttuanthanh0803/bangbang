# Tank Parity Review Report: `tank_assassin` (`10000048`)

- **Tank**: `10000048` (Assassin / Sát thủ)
- **Python oracle (read-only)**: `server/domain/actions/assassin_actions.py` (`AssassinActions`, `572` lines)
- **Go implementation**: `server-go/internal/domain/tanks/assassin.go` (`AssassinBehavior`, `873` lines)
- **Dedicated parity tests**: `server-go/internal/domain/tanks/assassin_parity_test.go` (`775` lines)
- **Recommended manifest status**: `in_review` (`assassin.go` parity fixes are complete and pass `-race` E2E + golden diff tests; cross-package items in unowned `kakashi.go`, `bots/`, and `modes/` remain outside this task's file ownership)

## Findings

All 7 identified parity gaps inside `server-go/internal/domain/tanks/assassin.go` were fixed and verified against the Python oracle:

1. **[Critical — Fixed in `assassin.go:65-66`] Missing `HandlesSlot0Cast()` fallback guard**:
   - **Cause**: `AssassinBehavior` inherited `BaseBehavior.HandlesSlot0Cast() == false`, causing `TankActor.executeCast` to fall through to generic slot-0 base shots whenever Assassin rejected `Cast(0)` (`start == dest`, `!Map.Inside(dest)`, `Blocked`, `SkillSealed`, or cooldown), unintentionally mutating cooldowns or breaking external stealth buffs (`358902` etc.).
   - **Fix**: Added `func (*AssassinBehavior) HandlesSlot0Cast() bool { return true }` (`assassin.go:66`).

2. **[Critical — Fixed in `assassin.go:91-153, 257-262, 739-741, 823-825, 838, 850-853`] Missing `CooldownPacket`, Space charge slot sync, CDR slot exemption, and duplicate `S1572` suppression**:
   - **Cause**: Go lacked `CooldownPacket` override for slot `2` (`322311` recast vs `322301` stack count & `spaceNextCharge`), did not synchronize `CooldownSlot.Charges`/`NextCharge` (`syncSpaceSlot`), passed slot `-1` or hardcoded values inconsistently for CDR (`1000ms` slot-2 use lock must be exempt via `slot=2`, whereas `6000ms` charge refill scales via `slot=-1`), and emitted duplicate `S1572` packets inside `Cast` when driven through `Arena.HandleInput`.
   - **Fix**: Implemented `syncSpaceSlot` (`assassin.go:91-113`), `CooldownPacket` (`assassin.go:117-136`), slot-aware `SkillCooldown` (`1000` with `slot=2`, `6000` with `slot=-1`), and `a.ActiveCaster != self || a.CurrentSlot != slot` guards in `Cast` and `RemoveBuff(322302)`.

3. **[High — Fixed in `assassin.go:440-535, 579`] `HandleFlight` & `dashStep` missing absorb/water-wall/dodge/rect-hitbox guards**:
   - **Cause**: `HandleFlight` lacked `proj.Kind != "bullet"` check, `a.CheckAbsorbed` (`Zoro 351401`), `a.WaterWallRects(nowMS)` stop handling (`ExpiredBullets` on water wall vs `BlownBullets` on static wall for `322100`), `arena.ActorContact` (covering `MapActorRect` and movement sweep) + `sort.SliceStable` tie-break (`frac`, `id`), and `self.ProjectileBlockedInArena` (`Daredevil 10000115` dodge). `dashStep` also omitted `arena.ActorContact`.
   - **Fix**: Rewrote `HandleFlight` (`assassin.go:440-535`) and updated `dashStep` (`assassin.go:579`) to mirror Python's `actor_contact` + sorted hits plus arena absorb/water-wall/dodge hooks.

4. **[High — Fixed in `assassin.go:75-89`] Missing `ShiftDeadlines` implementation for pause/resume (`Arena.ShiftAll`)**:
   - **Cause**: Active `dash.previous` and `mark.end` timestamps did not shift during `Arena.ShiftAll`, breaking swept contact checks and `_own_mark` checks after pause/resume. (`spaceNextCharge` is registered via `a.RegisterDeadline(&as.spaceNextCharge)` in `OnSpawn`.)
   - **Fix**: Added `ShiftDeadlines(deltaMS int64)` (`assassin.go:75-89`) shifting `as.dash.previous` and `mark.end` without double-shifting `as.spaceNextCharge`.

5. **[Medium — Fixed in `assassin.go:168, 645`] `isolated` NPC filter and `stabTarget` summon filter mismatches**:
   - **Cause**: `isolated` checked `!other.IsNPC` instead of `!other.IsMapObject` (Python checks `not a.info.get('map_object')`, so allied non-MapObject NPCs within `300px` break isolation). `stabTarget` omitted `!actor.IsSummon` when Go `SpawnSummon` actors leave `NPCTemplateID == 0`.
   - **Fix**: Updated `isolated` (`assassin.go:168`) to `!other.IsMapObject` and `stabTarget` (`assassin.go:645`) to `!actor.IsNPC && !actor.IsSummon && actor.NPCTemplateID == 0`.

6. **[Medium — Fixed in `assassin.go:68-71, 122, 128, 156, 177, 195, 211, 719`] Kakashi `BorrowableBehavior` isolation**:
   - **Cause**: Running borrowed E via `KakashiBehavior` needs `SetBorrowedMode(true)` so `OnSpawn` does not apply `322102`/`322103`, `Update` does not maintain `322101`, `syncVisibility` does not set `UntargetableFlag` (`borrowed_e_rules.py` `assassin_visibility`), and non-slot-1 casts are rejected.
   - **Fix**: Implemented `SetBorrowedMode(borrowed bool)` (`assassin.go:69-71`) and gated passive/cooldown/visibility hooks accordingly.

7. **[Low — Fixed in `assassin.go:239, 322-326, 350`] Normal basic crit flag, mark `Harmful` flag, and `RemoveBuff` nil guard**:
   - **Cause**: `deal` set `CanCrit: critHandled` instead of `CanCrit: basic` (blocking passive/crystal crits on non-Frenzy basics unlike Python's `can_critical=basic and school != 'true'`), `applyMark` passed `RejectBuff` without `Harmful: target.Camp != self.Camp`, and `RemoveBuff` lacked a nil check on `buff`.
   - **Fix**: Set `CanCrit: basic` (`assassin.go:322`), `Harmful: target.Camp != self.Camp` (`assassin.go:350`), and `if buff == nil { return }` (`assassin.go:239`).

8. **[External Blocker — Unowned Files Only; Zero Fixes Made Outside `assassin.go`]** Remaining discrepancies live in unowned files and are documented in `## Cross-package callers/callees audit`:
   - `server-go/internal/domain/tanks/kakashi.go:799` strips borrowed Assassin `322201` stealth after `Cast(1)` (`breakBorrowedStealth` lacks pre-cast stealth version snapshot from `kakashi_borrowing.py:132,177`).
   - `server-go/internal/domain/bots/profiles.go:407-420, 652-659` & `profiles_ai01_20.go:338` simplify `bot_ai09.py` decision heuristics and omit `BuffSources[322404] == actor.ID` in `MarkMatch`.
   - `server-go/internal/domain/modes/entry_snapshot.go:181-215` omits idle slot `0`/`2` `S1579`/`S1572` reconnect packets from `battle_persistence.py:525`.
   - `server-go/internal/domain/modes/world_boss_npc.go` & `pk_runtime.go` currently fail `go build ./...` due to concurrent external edits in `modes`.

## Function map

| Python symbol (`assassin_actions.py`) | Go symbol (`assassin.go`) | Status / notes |
|---|---|---|
| `SLOTS` (`12`) | `assassinSlots` (`16`) | Exact match (`0:322100, 1:322201, 2:322301, 10:322401`) |
| `AssassinActions.__init__` (`16-20`) | `newAssassinBehavior` (`58-63`) | Exact match (`spaceCount=3`, `marks` OrderedMap) |
| — (`tank_actions.cast` fallback) | `HandlesSlot0Cast` (`66`) | Added to block `BaseBehavior` slot-0 fallback |
| — (`borrowed_e_rules.py:125-135`) | `SetBorrowedMode` (`69-71`) | Added (`arena.BorrowableBehavior`) |
| — (`deadline.py` / `Arena.ShiftAll`) | `ShiftDeadlines` (`75-89`) | Shifts `dash.previous` & `mark.end`; `spaceNextCharge` registered on `Arena` |
| — (`Cooldowns` charge sync) | `syncSpaceSlot` (`91-113`) | Syncs slot `2` `Charges{Maximum:3, Available}` & `NextCharge` |
| `AssassinActions._cooldown` (`22-37`) | `CooldownPacket`, `emitCD` (`117-153`) | Exact match incl. `322311` recast & `spaceCount`/`spaceNextCharge` |
| `AssassinActions._basic_slot` (`39-40`) | `OnSpawn` lines `204-205` | Emits slot `0` `S1579` + `S1572` |
| `AssassinActions._space_slot` (`42-43`) | `OnSpawn`, `RemoveBuff`, `Cast` | Emits slot `2` `S1579` + conditional `S1572` |
| `AssassinActions._stab_target` (`45-71`) | `stabTarget`, `compareHPRatio` (`637-696`) | Matches NPC/summon, stealth `26`/`32`, `team_visible`, `<=72` cursor & min HP% |
| `AssassinActions._isolated` (`73-81`) | `isolated` (`165-174`) | Fixed `!other.IsMapObject` filter within `300.0` |
| `AssassinActions.attr_bonus` (`83-86`) | `AttrBonus` (`176-181`) | Cancels XML `322101` `+0.25` via `-0.25` when unborrowed |
| `AssassinActions._visibility` (`88-90`) | `syncVisibility` (`155-163`) | Sets `UntargetableFlag = has26 && !has32` unless borrowed |
| `AssassinActions._speed` (`92-96`) | `Speed` (`183-192`) | Subtracts `pycompat.Round(iSpeed * 0.25)` when `322113 && 322203` |
| `AssassinActions.on_spawn` (`98-103`) | `OnSpawn` (`194-208`) | Registers `spaceNextCharge`, applies `322102`/`322103`, emits slots `0`/`2` |
| `AssassinActions.update` (`105-124`) | `Update` (`210-236`) | Dash motion end, `322101` toggle, visibility sync, Space recharge loop |
| `AssassinActions.remove_buff` (`126-139`) | `RemoveBuff` (`238-266`) | `322201` -> strips `202..204` + grants `322211..322214` (`3000ms`), `322302` Space sync |
| `AssassinActions._reveal` (`141-142`) | `reveal` (`268-271`) | Removes `322201` and `322303` |
| `AssassinActions.blocked` (`144-145`) | `Blocked` (`273-275`) | Returns `as.ready != nil || as.dash != nil` |
| `AssassinActions._end_dash` (`147-157`) | `endDash` (`277-291`) | Snaps position, clears `Motion`/`ForcedUntil`, `StopMove`, strips `322311/312/341/50353` |
| `AssassinActions.interrupt` (`159-166`) | `Interrupt` (`293-304`) | Ends dash, clears `ready` + `S1583(322401)`, clears `UntargetableFlag` if dead |
| `AssassinActions.on_target_death` (`168-170`) | `OnTargetDeath` (`306-308`) | Deletes `marks[victim.ID]` |
| `AssassinActions._deal` (`172-203`) | `deal` (`310-337`) | Isolated `1.25x` mult, `CanCrit: basic`, kill reset of slots `1`/`10` + `322113` |
| `AssassinActions._mark` (`205-224`) | `applyMark` (`349-395`) | `RejectBuff(EffectType:201, Harmful)`, `322402..407/409`, queues `3000ms` detonation |
| `AssassinActions._own_mark` (`226-238`) | `ownMark` (`339-347`) | Validates deadline, `targetGen`, `322404` presence & buff version |
| `AssassinActions._basic_hit` (`240-272`) | `basicHit` (`397-438`) | `1.8x` stab, mark `+25%`, `322322` stacks `+25%/stk`, Frenzy `1.5x`, first-hit heal+stun |
| `AssassinActions._flight` (`274-331`) | `HandleFlight` (`440-535`) | `CheckAbsorbed`, `ActorContact` + `sort.SliceStable`, water/static wall, `ProjectileBlockedInArena` |
| `AssassinActions._start_dash` (`333-345`) | `startDash` (`537-556`) | `720` speed dash, `50353`, `StopMove` + `MoveEvent`, queues `dashStep` |
| `AssassinActions._dash_step` (`347-418`) | `dashStep` (`558-635`) | Track/pierce hit sweep (`ActorContact`), `+240px` pierce, `322332`/`322341`, re-chase |
| `AssassinActions._event` (`420-476`) | Queued closures in `applyMark`, `scheduleWarn`, `Cast`, `dashStep` | Same-tick ordering for `assassin_warn` (`1000ms`), `assassin_ready` (`100ms`), `assassin_mark_end` (`3000ms`) |
| `AssassinActions.cast` (`478-572`) | `Cast` (`715-869`) | Slots `1` (`322201`), `2` recast (`322311`), `0` (`322100`), `10` (`322401`), `2` roll (`322301`) |

## Cross-package callers/callees audit

- **Battle Core (`server-go/internal/domain/arena/actor.go`, `arena.go`, `crystal_combat.go`, `battle_levels.go`)**: Verified `322214` (`25%` all-damage reduction), `322305` (`50%` all-damage reduction), `322211..322214` / `322402` speed modifiers, `358902` / `30105` / `510501` stealth reveals on `Cast`/`Shoot`, `TeamSpaceCooldowns` calling `CooldownPacket`, Crystal CDR hook scaling `SkillCooldown(6000, -1)` and exempting `SkillCooldown(1000, 2)`, and `Arena.ShiftAll` invoking `ShiftDeadlines` cleanly.
- **Kakashi Borrowing (`server-go/internal/domain/tanks/kakashi.go` vs `server/domain/battle/kakashi_borrowing.py`, `borrowed_e_rules.py`)**:
  - `assassin.go` implements `arena.BorrowableBehavior` (`SetBorrowedMode`) matching `borrowed_e_rules.py:125-135` (`322101` isolated off, `UntargetableFlag` suppressed on borrowed `322201`).
  - **Cross-package finding in unowned `kakashi.go:799`**: `castBorrowed` unconditionally calls `k.breakBorrowedStealth(a, self, nowMS)` after `sess.donor.Cast(...)` without comparing stealth buff versions before vs after `Cast` (`kakashi_borrowing.py:132,177`), which removes borrowed Assassin `322201` immediately on cast.
- **Bot AI (`server-go/internal/domain/bots/profiles.go`, `profiles_ai01_20.go`, `execution.go` vs `server/domain/bots/bot_ai09.py`)**:
  - `execution.go:49-59` (hold attacks while `322201` active) and `profiles.go:319-320` (`322302` recast ready check) are wired cleanly.
  - **Cross-package finding in unowned `bots/`**: `profiles_ai01_20.go:338` omits `&& target.BuffSources[322404] == actor.ID` from `bot_ai09.py:21`; `profiles.go:407-420` omits the incoming-threat check in `SupportChoices`; `profiles.go:652-659` simplifies `bot_ai09.py`'s `ready/dash` guard, `stab_choice`, `460px` R range, and `mobility` roll.
- **Reconnect Snapshot (`server-go/internal/domain/modes/entry_snapshot.go:181-215` vs `battle_persistence.py:525`)**: Active Space charge state (`Charges.Available` / `NextCharge`) is kept synced via `syncSpaceSlot`; idle slots `0`/`2` on reconnect are skipped by shared `entry_snapshot.go:186` and always encoded as `S1572` rather than `S1579`.
- **Workspace Build Status**: `cd server-go && go build ./internal/domain/tanks` succeeds cleanly. `go build ./...` currently fails in unowned `internal/domain/modes/world_boss_npc.go` (`823, 830, 850, 977, 999, 1000`) and `internal/domain/modes/pk_runtime.go` (`12`).

## Known Python bugs ported faithfully

1. **`HandleFlight` & `dashStep` untargetable check (`assassin_actions.py:287-291, 359-364` -> `assassin.go:463, 576`)**: Neither Python nor Go checks `target.IsUntargetable(...)` in projectile or track/pierce dash hit sweeps (`322100`, `322401`, `322311` still hit non-stasis untargetable targets along their path).
2. **`322101` `AttrBonus` `-0.25` cancellation (`assassin_actions.py:83-86` -> `assassin.go:176-181`)**: `BuffTemplate_table.xml` defines `322101` with `nEffectType=201, nTypeParam=1, fEffectValA=0.25`; both Python and Go subtract `0.25` in `AttrBonus` so ATK/AP/heal are unaffected, applying the `+25%` isolated damage multiplier strictly inside `deal`.
3. **`322113 + 322203` speed cap (`assassin_actions.py:92-96` -> `assassin.go:183-192`)**: Both subtract `round(iSpeed * 0.25)` when kill speed (`+200%`) overlaps E stealth speed (`+25%`), yielding `510` at base speed `170`.
4. **Death/respawn state persistence (`assassin_actions.py:98-103, 168-170, 456-475`)**: `OnSpawn` does not wipe `marks`, `spaceCount`, `spaceNextCharge`, or `cooldowns`, and `OnTargetDeath` deletes `marks[victim.ID]` without detonating. When the Assassin dies/respawns (`Generation` increments), an already-planted `322404` mark still detonates at `+3000ms` (using `mark.sourceGen`), omitting the kill cooldown reset + `322113` speed buff because `gen != self.Generation`.

## Python-oracle verification

Executed Python `BattleArena` oracle runs on `data/bangbang.sqlite3` (`map=101`, `seed=1048`, Lv5 Assassin `2784 HP / 341 ATK / 170 Speed / 1000 FireInterv` vs Lv5 Gundam `2816 HP / 128 Armor / 141 EgArmor`) and verified exact `Decimal` parity in `assassin_parity_test.go`:
- Isolated basic `322100`: Gundam `2816 -> 2478.599`.
- E `322201`: Speed `212` (`510` during `322113 + 322203`), targetable during `750ms` `322202`, untargetable at `T+760ms`, `305221` warning delayed until `T+1000ms`. Break stealth grants `322211..322214` for `3000ms` (`FireInterval=667ms`); incoming `1000` physical basic under `322214` deals `507.901` (`2784 -> 2276.099`).
- Space `322301`: Roll lands `(684, 612)` with `500ms` `322303` stealth; incoming `1000` physical basic under `322305` deals `338.600` (`2784 -> 2445.400`). Recast stab hits Gundam at `(750, 612)`, pierces to `(967, 612)`, deals `607.322` (`2816 -> 2208.678`), and grants `1` stack of `322322`.
- Crystal CDR `(16, 2, "0.2")`: Slot `2` use lock remains `1000ms` (exempt); slot `2` charge refill scales to `7200ms`; slot `1` E scales to `12000ms`.
- R `322401`: Piercing bolt hits Gundam (`2816 -> 2394.249`) + applies `322404` (`3000ms`); after `Arena.ShiftAll(+5000ms)`, first marked basic hits `2394.249 -> 1972.498`, heals wounded Assassin `1784 -> 2295.500`, and applies `322431` stun; shifted mark detonation deals `210.876` true damage (`1972.498 -> 1761.622`) + `322412`. Pre-death mark detonating after Assassin respawn deals `2394.249 -> 2288.811` without resetting new-life cooldowns.

## Tests added / run

Added `server-go/internal/domain/tanks/assassin_parity_test.go` with 5 E2E packet/oracle tests driving real `Arena.HandleInput` (`C501`/`C503`/`C510`), `Arena.Step`, and `Arena.ShiftAll`:
1. `TestAssassinSpawnIsolationAndSlot0StealthReject` (`322102`/`322103`, `S1579`/`S1572` spawn, `TeamSpaceCooldowns` / `CooldownPacket(2)`, `!IsMapObject` isolation check, `HandlesSlot0Cast` preservation of `358902` on rejected `C510`/`C503(0)`, isolated `322100` damage `2478.599`).
2. `TestAssassinStealthWarnFrenzyAndKillReset` (`E` `322201` single `S1572`, speed `212`, `750ms` `322202` fade-in, `1000ms` `305221` warning, `322211..322214` `3000ms` Frenzy, `667ms` fire interval, `322214` incoming reduction `2276.099`, kill reset of slots `1`/`10` + `322113`, `510` speed cap with `322113 + 322203`).
3. `TestAssassinSpaceRollRecastStabStackingAndCDRExemption` (`322301` roll `S1579`/`S1572` + `Fire`/`ExpiredBullets`, `500ms` `322303`, `322305` `2445.400`, blocked recast during roll, enemy summon exclusion in `stabTarget`, recast stab pierce `(684,612) -> (967,612)`, `2208.678` + `322322` stack `1`, recharge to `3` clearing `NextCharge`, Crystal CDR `1000ms` exempt vs `7200ms` charge / `12000ms` E).
4. `TestAssassinCrossbowReadyInterruptMarkDetonationAndShiftAll` (R `322401` ready + stun `S1583` interrupt, `2394.249` + `322404` mark, `Arena.ShiftAll(+5000ms)` preserving first-hit amp `1972.498`, heal `2295.500`, `322431` stun, shifted detonation `1761.622`, `ShiftAll(+4000ms)` dash landing `(684,612)`, and mark detonation after caster death/respawn `2288.811` without cooldown reset).
5. `TestAssassinFlightGuardsAndKakashiBorrow` (`Zoro 351401` absorb, `Daredevil 10000115` `ProjectileBlockedInArena`, `ThuyTinh` `WaterWallRects` stopping `322401` with `ExpiredBullets`, `MapActorRect` `ActorContact`, and `SetBorrowedMode(true)` passive/untargetable isolation).

Exact commands and observed results after final edits to `assassin.go` and `assassin_parity_test.go`:
- `cd /opt/project/BangBang_Offline/server-go && gofmt -w internal/domain/tanks/assassin.go internal/domain/tanks/assassin_parity_test.go` -> PASS (clean exit `0`).
- `cd /opt/project/BangBang_Offline/server-go && go test -v -race -count=1 -run "Test.*Assassin|TestGoldenDiffAllM2Scenarios/assassin_10000048|TestGoldenDiffAll81M6Tanks" internal/domain/tanks/assassin_parity_test.go internal/domain/tanks/golden_diff_test.go internal/domain/tanks/all_91_tanks_test.go` -> PASS (`8.146s`, all 5 `TestAssassin*`, `TestGoldenDiffAllM2Scenarios/assassin_10000048`, and all 81 `TestGoldenDiffAll81M6Tanks` passed).
- `cd /opt/project/BangBang_Offline/server-go && go build ./internal/domain/tanks && go test -race -count=1 -run "Test.*Assassin|TestGoldenDiffAll81M6Tanks" ./internal/domain/tanks/...` -> PASS (`TANKS_BUILD_OK`, `ok github.com/bangbang/server-go/internal/domain/tanks 7.975s`; `go build ./...` failed on external concurrent files `internal/domain/modes/world_boss_npc.go` and `pk_runtime.go`).
- `cd /opt/project/BangBang_Offline/server-go && go test -v -race -count=1 -run "Test.*Assassin|TestGoldenDiffAllM2Scenarios/assassin_10000048|TestGoldenDiffAll81M6Tanks|TestAll91PlayableTanksRegisteredAndDeadlineSafe|TestReflectionAllM2TankStates" ./internal/domain/tanks/...` -> PASS (`ok github.com/bangbang/server-go/internal/domain/tanks 144.746s`: `TestAll91PlayableTanksRegisteredAndDeadlineSafe` `124.71s`, all `81` `TestGoldenDiffAll81M6Tanks`, all `5` `TestAssassin*`, `TestGoldenDiffAllM2Scenarios/assassin_10000048`, `TestReflectionAllM2TankStates` `18.01s`).
