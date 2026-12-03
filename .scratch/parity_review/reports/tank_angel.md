# Parity Audit Report: `tank_angel` (`10000061`)

- **Python Oracle:** `server/domain/actions/angel_actions.py` (`AngelActions`)
- **Go Implementation:** `server-go/internal/domain/tanks/angel.go` (`AngelBehavior`)
- **Dedicated E2E Parity Tests:** `server-go/internal/domain/tanks/angel_parity_test.go`
- **Recommended Status:** `in_review` (all `angel.go` tank-layer findings fixed; blocked from full `go build ./...` / `go test` verification by pre-existing compile errors in shared core file `server-go/internal/domain/arena/actor.go`, plus bot AI Fallen-form gaps in `server-go/internal/domain/bots/`)

## Findings

1. **[HIGH -> FIXED] Missing `HandlesSlot0Cast()` caused rejected slot-0 casts to fall back to generic physical basic shot (`angel.go:48`)**:
   - Python (`angel_actions.py:223-232`, `tank_actions.py:1895-1912`) handles all slot-`0` validation inside `AngelActions.cast()` and returns `[]` on rejection (`Blocked`, `SkillSealed`, cooldown, or `start == dest`) without altering `pk_safe_until`, stealth (`358902` / `30105` / `510501`), or cooldowns.
   - Go previously omitted `HandlesSlot0Cast() bool`, so when `Cast` returned `false` on rejected slot-`0` requests (`C510` `start == dest` or `C503` `slot=0` during Sanctuary attack lock or Fallen E ready windup), `TankActor.executeCast` (`actor.go:3268-3287`) fell through to the default generic physical basic attack path, clearing `PKSafeUntil`, mutating cooldowns, and stripping stealth (`358902` / `30105`).
   - Fixed by adding `func (t *AngelBehavior) HandlesSlot0Cast() bool { return true }`.
2. **[HIGH -> FIXED] Missing `CooldownPacket` override, duplicate `S1572` guard, and slot-aware `SkillCooldown` (`angel.go:50-57, 79-82, 152-155, 264, 373-375`)**:
   - Python (`angel_actions.py:23-30, 238-240, 293`) formats cooldown packets via `_skill(slot)` for the active form (`SLOTS` vs `FALLEN`), passes `slot` to `self.skill_cooldown(base_cd, slot)`, and emits one `S1572` per cast (plus `S1579`/`S1572` across `[0, 1, 2, 10]` on `on_spawn` and `_switch`).
   - Go previously omitted `CooldownPacket`, causing `TankActor.CooldownPacket` (used by `TeamSpaceCooldowns` and `executeCast`) to read stale `CooldownSlot.SkillID` values (e.g., Holy `336301` while in Fallen form prior to first Space cast, or Fallen `336701` after respawn). Additionally, `Cast` called `skillCooldown(a, baseCD)` without `slot` and called `t.emitCD` unconditionally (which would duplicate `S1572` alongside `executeCast`'s `CooldownPacket` emission).
   - Fixed by implementing `CooldownPacket`, synchronizing `self.SetCooldown(s, t.skill(s), self.CooldownEnd(s))` in `OnSpawn` and `switchForm`, switching `Cast` to `self.SkillCooldown(a, baseCD, slot)`, and gating `t.emitCD` in `Cast` with `if a.ActiveCaster != self`.
3. **[HIGH -> FIXED] `HandleFlight` (`336211`) omitted `ProjectileBlockedInArena` (`angel.go:210`)**:
   - Python (`angel_actions.py:153`) checks `if target.camp != self.camp and self.projectile_blocked(target, now):` on `336211` orb contact, expiring the bullet without damage or bouncing when blocked by `323401`/`382121`/`334212`/`341401`/`318402` or Daredevil's projectile dodge.
   - Go previously checked only `a.CheckAbsorbed(...)` (`angel.go:183`), bypassing `ProjectileBlockedInArena`.
   - Fixed to `if tgt.Camp != self.Camp && (self.ProjectileBlockedInArena(a, tgt, proj.Basic, nowMS) || a.CheckAbsorbed(self, proj, start, end, proj.Previous.AtMS, nowMS))`.
4. **[HIGH -> FIXED] `Direction: 0` & duplicate `MoveEvent` in `switchForm`, `angel_pull`, and `angel_sanctuary` (`angel.go:59-68, 146-150, 327, 352-355`)**:
   - Python (`combat_protocol.py:32-33`, `angel_actions.py:83, 195, 218`) encodes `move_event` (`<IhhhBB`) with `direction=8` (`NONE`) for forced moves/dashes/snaps, emitting one `MoveEvent` per displacement. `ImmediatePositions` (`packets.go:1131`) specifically requires `kind == 5 && direction == 8 && speed == 0` to convert authoritative snaps into `S1554 NotifyStopMove`.
   - Go previously called `SetMotion(..., dir=0, ...)` and `kit_helpers.go:emitMoveScene` (`Direction: 0`), emitting duplicate `MoveEvent`s on `switchForm` (`Kind: 4`) and Sanctuary knockback (`Kind: 1`), and emitting `Direction: 0` on Fallen E pull snaps (`Kind: 5`), breaking `ImmediatePositions`.
   - Fixed by passing `dir=8` to `SetMotion` and emitting via `emitAngelMove` (`Direction: 8`).
5. **[MEDIUM -> FIXED] Live-loop AoE re-entrancy parity & `OnControl` fallback (`angel.go:115-118, 306-309, 365-368`)**:
   - Python (`angel_actions.py:178-179, 289-290`) snapshots `enemies(self, area=True)` and tests `in_cone` / `dist <= 216` against `target.position_at(now)` inside each loop iteration. Go previously pre-filtered positions via `coneEnemyTargets` / `areaEnemyTargets(..., 216, ...)`. Switched both loops to `areaEnemyTargets(..., -1, ...)` with per-iteration `inCone` / `Dist <= 216` checks.
   - Updated `OnControl` to check `buff.EffectType` before falling back to `buffRow(a.Catalog, buff.TemplateID)`.
6. **[EXTERNAL BLOCKER — SHARED CORE & BOTS OUTSIDE OWNED FILES]**:
   - **Build blocker (`server-go/internal/domain/arena/actor.go:250, 1339, 2502`)**: Uncommitted edits in the shared core file `actor.go` fail to compile (`undefined: dc`, `undefined: decMulStr`, `undefined: apdCmp`), blocking `go build ./...` and `go test ./internal/domain/tanks/...` until fixed by the core owner.
   - **Cross-package Bot AI gap (`server-go/internal/domain/bots/profiles.go`, `profiles_ai01_20.go`)**: Python `bot_ai12.py` inspects `actor.fallen` and `actor.sanctuary` for `desired_range` (`190` vs `300`), `support_choices` (escape R when `fallen && (recovering || hp < 0.45)`), and `choices` (Fallen Space/E vs Holy E/R). Go `profiles.go` and `profiles_ai01_20.go` handle only the non-fallen Holy form; left untouched per strict `angel.go`-only file ownership.

## Function map

| Python (`AngelActions`) | Go (`AngelBehavior`) | Status | Notes |
|---|---|---|---|
| `SLOTS`, `FALLEN`, `__init__` | `angelSlots`, `angelFallen`, `AngelBehavior`, `NewAngelBehavior` | `match` | Tracks `fallen`, `ready`, `sanctuary`; `angelCast` holds no `Deadline` fields (scheduled via `Arena.Queue`, shifted by `ShiftAll`) |
| `_skill(slot)` | `skill(slot)` | `match` | Returns `angelFallen[slot]` when `fallen`, else `angelSlots[slot]` |
| `_cooldown(slot, changed)` | `CooldownPacket`, `emitCD` | `match` | Emits `S1579` when `changed && self.ID == 1`, else `S1572` with `<IBbQQI` (`26B`) |
| `on_spawn(now)` | `OnSpawn` | `match` | Resets `fallen/ready/sanctuary`, applies permanent `336401`, emits `S1579`/`S1572` for `[0, 1, 2, 10]` |
| `_speed(now)` | `SpeedOverride` | `match` | Returns `0, true` while `ready != nil` |
| `blocked(action, now)` | `Blocked` | `match` | Blocks all actions while `ready != nil`; blocks `"attack"` while `sanctuary != nil` |
| `interrupt(now)` | `Interrupt` | `match` | Clears `ready` and emits `S1583 (336601)`; clears `sanctuary` only if `!self.Alive`; calls `SyncSpeed` |
| `update(now)` | `Update` | `match` | Interrupts active `ready` when `SkillSealed(a, 1, nowMS)` is true |
| `on_control(source, template, now)` | `OnControl` | `match` | Interrupts active `ready` on harmful buff `nEffectType` in `{30, 35, 66}` |
| `_switch(start, dest, now)` | `switchForm` | `match` | Swaps `fallen`, removes/applies form buffs + `336109`, `720px/s` `360px` `Kind=4` `Direction=8` dash, resets slot `1` CD to `0`, emits `[0, 1, 2, 10]` cooldowns |
| `_next_bounce(cast, pos, now)` | `nextBounce` | `match` | Up to 4 bounces (`<=336px`, alive, `!IsUntargetable`, ally or `TeamVisible`, unvisited), `1.78 * 0.8^index` scaling, `ThroughWalls: true` |
| `_flight(flight, now)` | `HandleFlight` | `match` | Tracks `336211` target, emits `S1562` retarget, checks `ProjectileBlockedInArena` & `CheckAbsorbed`, heals ally / deals energy dmg to enemy, triggers `nextBounce` |
| `_event('angel_pull')` | `Cast` queued `+500ms` callback | `match` | Emits `S1564` `336601` + `SyncSpeed`, live `408px` `20deg` cone `1.95x` physical dmg, pulls non-immune enemies `>72px` to `72px` with `Direction=8 Kind=5` |
| `_event('angel_sanctuary')` | `Cast` queued `+1000ms` callback | `match` | Live `240px` loop: allies get `336311` (`2s` immune), `2.96x` heal, `Cleanse`; enemies knocked `+240px` (`480px/s`, `Kind=1`, `Direction=8`); self gets `336314` |
| `cast(slot, start, dest, target_id, now)` | `Cast` + `HandlesSlot0Cast` | `match` | Slot `0` (`336100`/`336500`), slot `1` (Holy bounce / Fallen `500ms` pull), slot `2` (Holy `1s` Sanctuary / Fallen `216px` `4.55x` stun), slot `10` (`_switch`), `SkillCooldown` per slot |

## Cross-package callers/callees audit

- **`server-go/internal/domain/arena/actor.go`**:
  - `DamageImmune` (`actor.go:822-823`) enforces immunity for `336108`, `336507`, `336301`, `336311`.
  - `DefenseBuff` (`actor.go:907`) and `Damage` (`actor.go:2105`) enforce `25%` damage reduction for `336401` and `336503`.
  - `nonBuffedLoanTemplates` (`actor.go:1143`) suppresses XML `AttrBonus` for `336106`, avoiding double-application alongside `AngelBehavior.Cast`'s explicit `1.25x` `iAttack` multiplier.
  - `executeCast` (`actor.go:3248-3287`) invokes `HandlesSlot0Cast()` and `CooldownPacket(...)` on accepted casts, preserving stealth (`358902` / `30105` / `510501`) and `PKSafeUntil` on rejected casts.
- **`server-go/internal/domain/arena/packets.go`**:
  - `TeamSpaceCooldowns` (`packets.go:1178-1265`) invokes `CooldownPacket(a, 2, nowMS)` so teammate portraits track `336301` vs `336701` accurately.
  - `ImmediatePositions` (`packets.go:1106-1173`) converts Fallen E's `Kind=5, Direction=8, Speed=0` pull snap to `S1554 NotifyStopMove`.
- **`server-go/internal/domain/arena/arena.go`**:
  - `Arena.ShiftAll` (`arena.go:904-918`) shifts queued `+500ms`/`+1000ms` callbacks on `pending`, `FlightProjectile` (`336211`) deadlines, `Motion`, `Cooldowns`, and `Buffs` (preserving permanent `336401` `math.MaxInt64`).
- **`server-go/internal/domain/tanks/factory.go`**:
  - `NewBehavior(10000061, cat)` constructs `NewAngelBehavior()`.
- **`server-go/internal/domain/bots/`**:
  - `profiles.go` maps `10000061` to `ProfileAI12` (`LAST_STAND: {1, 2}`); as noted in Findings #6, `DesiredRange` and `profiles_ai01_20.go` (`SupportChoices`/`Choices`) omit `bot_ai12.py`'s Fallen-form and `sanctuary` branches (`AngelBehavior` itself exposes no dead exported hooks).
- **XML Templates (`data/xmlpack/`)**:
  - `TankBaseTemplate_table.xml` (`10000061`: `336100/336201/336301/336401/336101`).
  - `SkillTemplate_table.xml` (`336100`: `600ms/336px`; `336500`: `850ms/480px`; `336201`: `CD 6000`; `336211`: `500ms/336px`; `336601`: `CD 6000, Ready 500, cone 408/20`; `336301`/`336701`: `CD 25000, 216px`; `336101`/`336501`: `CD 8000, range 360`).
  - `BuffTemplate_table.xml` (`336401`/`336503`: `-1, type 29, 0.25`; `336101..336106`/`336501`: `-1`; `336107`/`336108`/`336502`/`336507`: `1000ms`; `336109`: `3000ms +50% speed`; `336301`: `1000ms type 21`; `336302`: `1000ms type 66`; `336311`: `2000ms type 21`; `336314`: `1100ms`; `336702`: `2000ms type 30`).

## Known Python bugs ported faithfully

- **`336211` orb bounce continues after caster death**: `angel_actions.py:156-161` executes healing, damage, and `_next_bounce` even if Angel died while the orb was in flight (`generation` is stored in `context` dict without being checked in `_next_bounce`).
- **Fallen `slot == 2` (`336701`) applies `336702` stun with `iHarmType=1` physical multiplier `1.25 * iAttack`**: `angel_actions.py:235, 291` applies the `1.25` Fallen multiplier in `cast` for both basic attacks and skills.
- **On-spawn/respawn leaves non-reset cooldown timers intact (`cooldowns` not zeroed on death/respawn)** while `_switch` resets only `cooldowns[1] = 0` (`angel_actions.py:80`).

## Python-oracle verification

- Ran Python `BattleArena` + `AngelActions` oracle scenarios against `data/bangbang.sqlite3` (`seed=1061`, Level 5 Angel `3776 HP / 288 ATK / 288 EgAtk / 155 Speed / 900 Interval` vs Level 5 Gundam `2816 HP / 128 Armor / 141 EgArmor`):
  - Holy basic `336100`: Gundam HP `2816 -> 2607.304`.
  - Holy E `336201` + `336211` bounce (`seed=1061`, wounded Angel + Ally): Angel `+642.240`, Ally `+512.640`, Gundam `-297.183`.
  - Holy Space `336301` (`T+1000ms` detonation): Angel `+852.480`, Ally `+852.480` + enemy `336702` stun cleansed, Gundam knocked `(564, 612) -> (804, 612)`.
  - Fallen R switch (`804, 612`), Fallen basic `336500` (`2816 -> 2546.673`), Fallen E pull (`2546.673 -> 2021.486`, pulled `(950, 612) -> (876, 612)` with `S1554 NotifyStopMove` via `immediate_positions`), Fallen Space `336701` (`2021.486 -> 796.050` + `336702` stun), Fallen -> Holy R switch + `336503` `25%` damage reduction (`1000 -> 750.000`).

## Tests added / run

- Added `server-go/internal/domain/tanks/angel_parity_test.go`:
  - `TestAngelSpawnHolyBasicAndSlot0StealthReject`
  - `TestAngelHolyEBounceCapBlockAndRetarget`
  - `TestAngelHolySanctuaryMoveCleanseImmunityAndKnockback`
  - `TestAngelSwitchFormCooldownPacketAndFallenCombo`
  - `TestAngelInterruptDeathRespawnAndShiftAll`
- Commands run:
  - `cd /opt/project/BangBang_Offline/server-go && gofmt -w internal/domain/tanks/angel.go internal/domain/tanks/angel_parity_test.go` -> PASS (0 formatting issues).
  - `cd /opt/project/BangBang_Offline/server-go && go build ./...` -> FAILED due to pre-existing/concurrent edit compile errors in shared core file `internal/domain/arena/actor.go` (`actor.go:250:31: undefined: dc`, `actor.go:1339:16: undefined: decMulStr`, `actor.go:2502:26: undefined: apdCmp`); `go test -race -count=1 -run "Test.*Angel|TestGoldenDiffAll81M6Tanks" ./internal/domain/tanks/...` could not execute because `internal/domain/arena` failed to compile.
