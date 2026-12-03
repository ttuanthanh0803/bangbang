# Parity Audit Report: `tank_aquaman` (`10000110`)

- **Python Oracle:** `server/domain/actions/aquaman_actions.py` (`AquamanActions`), plus `server/domain/battle/battle_runtime.py` (`_aquaman_absorbs`), `server/domain/battle/tank_actions.py`, `server/domain/bots/bot_ai08.py`, `server/domain/battle/borrowed_e.py`
- **Go Implementation:** `server-go/internal/domain/tanks/aquaman.go` (`AquamanBehavior`)
- **Dedicated E2E Parity Tests:** `server-go/internal/domain/tanks/aquaman_parity_test.go`
- **Recommended Status:** `fixed` (`aquaman.go` parity is 100% implemented and verified under `-race` against Python-oracle outcomes; full-repo `go build ./...` currently fails in unrelated shared package `server-go/internal/domain/modes` (`world_boss_npc.go`, `pk_runtime.go`), and cross-package Bot AI08 (`bots/`) omits `bot_ai08.py`'s Space recast/early-release and `r_window` branches outside owned files)

## Findings

1. **[HIGH -> FIXED] Missing `CooldownPacket`, `HandlesSlot0Cast`, `IsReady`, `ResourceProvider`, `BorrowableBehavior`, stale `CooldownSlot.SkillID`, and missing `S1572` on R combo follow-up (`aquaman.go:53-112, 260, 267, 326, 344, 513-534`)**:
   - **Missing `CooldownPacket` & stale `Cooldowns` `SkillID`:** Python (`aquaman_actions.py:30-43`) resolves `_skill(slot)` dynamically (`385111` when `shots == 2`, `385321` when `ready`, `385401 + 10*phase` when `r_window`) and formats all `S1579`/`S1572` cooldown packets from `_skill(slot)`. Go previously omitted `CooldownPacket`, causing `TankActor.CooldownPacket` (used by `TeamSpaceCooldowns`, `pk_runtime` resync, and `executeCast`) to report `385301` instead of `385321` while charging Space, `385401` instead of `385411`/`385421` during R combo, and `385100` instead of `385111` when the 3rd basic shot was primed (`Cast` slot `0` also called `SetCooldown(0, tmpl, ...)` before updating `shots`, and `Cast` slot `10` hardcoded `385401`). Fixed by adding `CooldownPacket`, syncing `SetCooldown` with `aq.skillForSlot(...)` in `OnSpawn`/`releaseCharge`/`Interrupt`/`Cast`, and gating trailing `emitCD(..., false)` in `Cast`/`releaseCharge` when `executeCast` emits `CooldownPacket`.
   - **Missing `S1572` on R follow-up (`phase < 2`):** Python (`aquaman_actions.py:317, 344`) emits both `self._cooldown(10, True)` (`S1579` for `id==1`, `S1572` otherwise) and `self._cooldown(10)` (`S1572`) when R hits and opens stage 1 or stage 2 (`anyHit && phase < 2`). Go previously called only `aq.emitCD(a, self, 10, true)` and omitted `S1572` for `id == 1`. Now fixed via `executeCast` emitting `CooldownPacket(10)` plus direct-call fallback.
   - **Missing capability hooks:** Added `HandlesSlot0Cast() bool { return true }` (blocks fallback to generic slot-0 shot on rejection), `IsReady() bool { return aq.ready != nil }` (for `TankActor.IsChannelingOrReady()`), `AddResource` (`arena.ResourceProvider` for Athena shield `359201` / Medusa / TimeGoddess / Doraemon MP hooks), and `SetBorrowedMode` (`arena.BorrowableBehavior` so Kakashi borrowed Aquaman E suppresses Aquaman's own cooldown packets while supplying `385201` to `donorSlotSkill`).
2. **[HIGH -> FIXED] `skillCooldown(a, ...)` ignored Crystal/BattleLevel/Military CDR on timer `endR` and ignored slot parameter (`aquaman.go:220, 360, 540`)**:
   - `endR` (`aqua_r_end` at `+3000ms` and `Interrupt` on death) runs with `a.ActiveCaster == nil`, causing `kit_helpers`/`factory.go:skillCooldown(a, 8000)` to bypass `self.SkillCooldown` completely (skipping Crystal, Military Rank, and BattleLevel CDR!). `Cast` slots `1` and `2` also passed `slot = -1` via `skillCooldown`. Switched all three to `self.SkillCooldown(a, 8000, 10)`, `self.SkillCooldown(a, 8000, 1)`, and `self.SkillCooldown(a, 15000, 2)`.
3. **[HIGH -> FIXED] `Direction: 0` instead of `Direction: 8` (`NONE`) on `MoveEvent` in Q dash, R target push, and R self-step (`aquaman.go:94-103, 376, 496, 509`)**:
   - Python (`combat_protocol.py:32-33`) encodes all forced `move_event` entries with `direction = 8`. Go previously called `emitMoveScene` (`Direction: 0`). Replaced with `emitAquaMove(..., direction=8)`.
4. **[HIGH -> FIXED] `releaseCharge` checked `TankID` instead of `NPCTemplateID` for summon exclusion and used `float64` instead of Decimal `radius` (`aquaman.go:240-269`)**:
   - Python (`aquaman_actions.py:103`) skips `target.info.get('npc_template') in (20006, 20017, 353201)`. Go checked only `tgt.TankID`. Fixed to check `tgt.NPCTemplateID` (`20006`, `20017`, `353201`) plus `tgt.TankID` fallback.
   - Python (`aquaman_actions.py:98-105`) computes `radius = 120 + 240 * ratio` in `Decimal` and compares `D(str(math.dist(...))) > radius`. Switched Go to `radiusDec` and `pycompat.ParseDecimal(strconv.FormatFloat(dist, 'g', -1, 64))` comparison, plus `SkillID: 385301` in `DamageOptions`.
5. **[MEDIUM -> FIXED] `aqua_decay` checked `<= 0` before `Quantize`, and `HandleFlight` dropped `DamageOptions` metadata (`aquaman.go:195-210, 566-578`)**:
   - In `aqua_decay`, Python (`aquaman_actions.py:200-201`) quantizes `max(D(0), shield.remaining - amount)` first and removes `385315` if `value == 0` (`< 0.0005` rounds to `0.000`). Go previously tested `rem.Sign() <= 0` before `Quantize`, leaving a `0.000` shield alive for an extra `250ms` tick. Fixed to clamp at `0`, quantize first, and remove `385315` when `q.Sign() <= 0`.
   - In `HandleFlight`, added `SkillID`, `BulletID`, `Reflected`, `Lifesteal` (gated on `proj.SourceGeneration == self.Generation`), `AttackerAP`, `SourceGeneration`, and `HasSourceGen: true` matching `actor.go:3089-3100`.
6. **[MEDIUM -> FIXED] `AbsorbProjectile` earlier-target filtering, `PrepareDisplacement` `start` fallback, and `OnControl` catalog fallback (`aquaman.go:175-193, 293-305, 362-366, 501-505, 541-547`)**:
   - Added `ProjectileTargetable` and `IsMapTurret` (`TargetID`) checks to `AbsorbProjectile` matching `battle_runtime.py:531-532`.
   - Preserved `start` when `PrepareDisplacement` did not interrupt/correct an active motion (`hadMotion && self.Motion == nil`), matching `aquaman_actions.py:253, 305, 323`.
   - Added `buffRow` lookup fallback when `buff.EffectType == 0` in `OnControl`.
   - Passed `SkillID` (`385211`, `385221`, `385401 + phase*10`) in Q and R `DamageOptions`.
7. **[EXTERNAL CROSS-PACKAGE BLOCKERS — OUTSIDE OWNED FILES]**:
   - **Full-repo build (`server-go/internal/domain/modes/world_boss_npc.go`, `pk_runtime.go`):** Concurrent edits outside owned files currently fail `go build ./...` (`p.TankBehavior.SkillSealed`, `DamageImmune`, `a.Finish`, `player.SlotSkillID`, unused import). `go build ./internal/domain/tanks/...` builds cleanly.
   - **Bot AI08 (`server-go/internal/domain/bots/profiles.go:306, 657-664`, `profiles_ai01_20.go:1508`):** Cross-package bot AI omits `bot_ai08.py`'s `recast` (`10000110` slot `2` while `ready`), `support_choices` Space early release, and `r_window` priority; left untouched per file ownership.
   - **Summon `NPCTemplateID` (`server-go/internal/domain/arena/arena.go`, `tanks/hulu.go`, `tanks/minion.go`):** `SpawnSummon` does not propagate `NPCTemplateID` (`20017`, `20006`) on spawned turrets/gourds; `aquaman.go` checks both `NPCTemplateID` and `TankID`.

## Function map

| Python (`AquamanActions`) | Go (`AquamanBehavior`) | Status | Notes |
|---|---|---|---|
| `SLOTS`, `CHARGE`, `__init__` | `aquamanSlots`, `aquamanCharge`, `AquamanBehavior`, `newAquamanBehavior` | `match` | Tracks `shots`, `ready`, `dash`, `rWindow`, `borrowed`; deadlines registered via `Arena.RegisterDeadline` |
| `_skill(slot)` | `skillForSlot(slot)` | `match` | Returns `385111` (`slot==0 && shots==2`), `385321` (`slot==2 && ready!=nil`), `385401+10*phase` (`slot==10 && rWindow!=nil`) |
| `_cooldown(slot, changed)` | `CooldownPacket`, `emitCD` | `match` | Emits `S1579` (`changed && self.ID == 1`) or `S1572` (`<IBbQQI`, `26B`); suppressed in borrowed mode |
| `_resource(delta)` | `self.AddMP`, `AddResource` | `match` | Clamped `[0, 100]`, suppressed while `NoelBoxID != 0`, emits scene `MP` on delta or force |
| `on_spawn(now)` | `OnSpawn` | `match` | Sets `MP=MaxMP=100`, clears transient state, syncs & emits `[0, 1, 2, 10]` CDs, schedules `aqua_energy` (`+3000ms`) |
| `_speed(now)` | `Speed` | `match` | Returns `0` while `ready != nil`, else `base` |
| `blocked(action, now)` | `Blocked` | `match` | Returns `ready != nil` for all actions; `Cast` early-release checks `slot == 2` before `Blocked` |
| `_aquaman_absorbs` (`battle_runtime.py`) | `AbsorbProjectile` | `match` | Intercepts `bullet` within `96px` during `dash != nil` unless static wall, water wall, or earlier targetable contact |
| `_basic_hit`, `_flight` | `HandleFlight` | `match` | Uses `piercingStep` (`pierce = (385111)`); `385111` applies `385112` (`250ms` root) + `3% MaxHP` heal; `+5 MP` per hit |
| `_end_r(now)` | `endR` | `match` | Clears `rWindow`, applies slot-10 CDR to `8000ms`, removes `385402`/`385412`, emits `S1579`/`S1572` |
| `_release(now)` | `releaseCharge` | `match` | Clears `ready` & `CHARGE` buffs, Decimal `radius = 120 + 240*ratio`, excludes `20006/20017/353201`, `1.145*(1+ratio)` dmg, `385302`/`385303`, emits CDs + `SyncSpeed` |
| `interrupt(now)` | `Interrupt` | `match` | Clears `ready` only if `!Alive` (emits CD `2`), stops active `dash` (`Direction=8, Kind=5`, removes `385202`), ends `rWindow` on death, `SyncSpeed` |
| `on_control(source, template, now)` | `OnControl` | `match` | Calls `Interrupt` on `nEffectType` in `{30, 35, 66}` with catalog lookup fallback |
| `_event('aqua_energy'\|'aqua_land'\|'aqua_whirl'\|'aqua_r_end'\|'aqua_release'\|'aqua_decay')` | Queued callbacks in `OnSpawn` & `Cast` | `match` | All 6 event handlers match generation/pointer/version guards, quantized `aqua_decay` zero threshold, and whirlpool pull + `385223` stun |
| `cast(slot, start, dest, target_id, now)` | `Cast` + `HandlesSlot0Cast` | `match` | Slot `0` (`385100`/`385111` + `385121`), slot `1` (`20 MP`, `960px/s` `480px` dash + `1.35x`/`1.87x`), slot `2` (`60 MP`, `3s` charge + early release `>=750ms` + `385315`), slot `10` (`30/0 MP`, 3-stage cone + `5%/10%` missing-HP heal + `10%` banker-rounded CDR) |

## Cross-package callers/callees audit

- **`server-go/internal/domain/arena/actor.go`**:
  - `executeCast` (`actor.go:3363-3385`) queries `HandlesSlot0Cast()` (preventing default physical shot fallback on slot-0 rejection) and `CooldownPacket(...)` (preserving stealth `358902`/`30105`/`510501` and `PKSafeUntil` on rejected casts, and emitting `S1572` once on accepted casts).
  - `CheckAbsorbed` (`actor.go:3010, 3139-3153`) and `factory.go:piercingStep` (`factory.go:405`) invoke `AquamanBehavior.AbsorbProjectile` during bullet flight.
  - `AddResource` (`actor.go:2556`) dispatches Athena shield `359201` MP refunds via `arena.ResourceProvider`.
  - `IsChannelingOrReady` (`actor.go:208`) queries `AquamanBehavior.IsReady()`.
  - `handleDeath` (`actor.go:1914`) calls `Interrupt(a, t, "death", nowMS)` before clearing buffs, ensuring `ready`, `dash`, and `rWindow` clean up identically to Python.
  - `SyncSpeed` (`actor.go:1603-1653`) observes `AquamanBehavior.Speed == 0` during Space charge, installs `50353` speed lock, emits `S1554` + `S1560(1, 0)`, and restores speed on `releaseCharge`.
- **`server-go/internal/domain/arena/packets.go`**:
  - `TeamSpaceCooldowns` (`packets.go:1240-1257`) calls `CooldownPacket(a, 2, nowMS)` so teammate portraits display `385321` during Space charge and `385301` after release.
  - `ImmediatePositions` (`packets.go:1106-1173`) converts `emitAquaMove(..., Speed: 0, Direction: 8, Kind: 5)` snaps (`Interrupt` and `aqua_whirl` pull) to `S1554 NotifyStopMove`.
- **`server-go/internal/domain/arena/arena.go`**:
  - `Arena.ShiftAll` (`arena.go:913-927`) shifts `aquaReadyState.begin`, `aquaDashState.begin/end`, and `aquaRWindow.end` (registered via `a.RegisterDeadline`), plus all queued `aqua_energy`, `aqua_land`, `aqua_whirl`, `aqua_r_end`, `aqua_release`, and `aqua_decay` timers, `Motion`, `Cooldowns`, `Buffs`, and `Shields`. (`DeadlineShifter` is intentionally omitted to avoid double-shifting `RegisterDeadline` entries.)
- **`server-go/internal/domain/tanks/kakashi.go`**:
  - `KakashiBehavior.AbsorbProjectile` (`kakashi.go:97-109`) delegates to borrowed `AquamanBehavior.AbsorbProjectile`.
  - `KakashiBehavior.castBorrowed` (`kakashi.go:748-806`) calls `SetBorrowedMode(true)`, reads `385201` via `CooldownPacket`, and executes Q dash without emitting `385201` cooldown packets on Kakashi.
- **`server-go/internal/domain/bots/`**:
  - `profiles.go:68, 112, 248, 657` routes `10000110` to `ProfileAI08` (`LAST_STAND: {2, 10}`, `DesiredRange: 140`), while `IsRecastSlot` and `AISupportChoices` omit Aquaman Space recast/early-release and `CombatChoices` omits `ready`/`dash`/`rWindow` checks from `bot_ai08.py` (noted as an external gap outside owned files).
- **XML Templates (`data/xmlpack/` via `combat_data`)**:
  - `TankBaseTemplate_table.xml` (`10000110`: `385100`, `385201`, `385301`, `385101`, `385401`).
  - `SkillTemplate_table.xml` (`385100`: `336px/600ms`; `385111`: `480px/700ms`; `385201`: `CD 8000, MP 20, range 480`; `385301`: `CD 15000, MP 60, range 240, iReadyTime 3000`; `385321`; `385401/385411/385421`: `CD 8000, MP 30/0, cone 180`).
  - `BuffTemplate_table.xml` (`385112`: `250ms` type `36`; `385121`: `3000ms` type `52` overridden to `-1` in code; `385202`: `1000ms` type `57` overridden to `duration`; `385213`: `900ms` type `49`; `385223`: `1000ms` type `30`; `385302`: `1500ms` type `30`; `385303`: `900ms` type `49`; `385311`: `3000ms` type `54`; `385312`: `3000ms` type `49`; `385313`: `3000ms` type `52`; `385314`: `3000ms` type `66 valB=59`; `385315`: `5000ms` type `28`; `385316`: `750ms` type `66 valB=4`; `385402`/`385412`: `3000ms` type `52`; `385408`: `500ms` type `66 valB=8`; `385423`: `500ms` type `30`).

## Known Python bugs ported faithfully

- **`aqua_whirl` executes even after Aquaman's death or respawn (`aquaman_actions.py:165-184`)**: `aqua_whirl` checks only target distance/alive/area-targetability at `due + 1000ms` without re-checking caster `alive` or `generation`.
- **Stage-3 R (`phase == 2`) emits both `_end_r` cooldown pair (`S1579` + `S1572`) and `cast`'s trailing `S1572` (`aquaman_actions.py:319, 344`)**: Produces 3 cooldown packets (`S1579`, `S1572`, `S1572` for `id == 1`, or 3x `S1572` otherwise) on final R strike or R miss.
- **`385121` applied with `duration=-1` (permanent until 3rd shot consumes it) (`aquaman_actions.py:247`)**: Overrides XML `iPersistTime=3000` so the 3rd empowered basic attack remains primed indefinitely until fired or Aquaman dies.
- **On-spawn/respawn leaves non-expired cooldowns intact (`aquaman_actions.py:51-58`)**: Resets `MP=100`, `shots=0`, and transient states while emitting existing `cooldowns[slot]` values across `[0, 1, 2, 10]`.

## Python-oracle verification

- Ran Python `BattleArena` + `AquamanActions` against `data/bangbang.sqlite3` (`seed=1008`, Level 5 Aquaman `4234 HP / 297 ATK / 224 Armor / 165 Speed / 1000ms Interval` vs Level 5 Gundam `2816 HP / 137 ATK / 128 Armor`):
  - 3-shot basic cycle (`444,612 -> 540,612`, initial Aquaman `HP=3734, MP=50`): Shot 1 `2816 -> 2590.430` (`S1579+S1572 385100`); Shot 2 `2590.430 -> 2364.860` (`S1579+S1572 385111`, applies `385121`); Shot 3 (`385111`) `2364.860 -> 2026.506`, Aquaman heals `3% MaxHP` (`3734 -> 3861.020`), removes `385121`, emits `S1579+S1572 385100`.
  - Q dash (`385201`) -> enemy bullet at `+100ms` absorbed in `96px` aura -> `aqua_land` at `+500ms` (`924,612`): Gundam `2816 -> 2511.481` -> `aqua_whirl` at `+1500ms`: Gundam `2511.481 -> 2089.666`, pulled to `(924, 612)` with `385223` stun.
  - Space charge (`385301`): `MP=40`, `Speed=0`, `385315` shield `4234.000` -> `4022.300` (`+250ms`) -> `3387.200` (`+1000ms`), `S1579+S1572 385321`; early release at `+1000ms` vs Gundam at exact `200px` (`644,612`) hits via Decimal `radius=200` -> `2816 -> 2471.630` + `385302` stun, `Speed=165`, `S1579+S1572 385301`; sub-`0.0005` shield (`211.7004 - 211.700 = 0.0004`) quantizes to `0.000` and removes `385315`; full `3000ms` auto-release at `360px` hits `2816 -> 2299.446` (`shield=1693.600`).
  - R 3-stage combo (`Aquaman HP=3234, MP=100, CD1=8000, CD2=15000`): Stage 1 (`+0ms`): Aquaman `3284.000, MP=80`, `CD1=7200, CD2=13500`, Gundam `2588.175`, `[S1572(1), S1572(2), S1579(385411), S1572(385411)]`; Stage 2 (`+600ms`): `3331.500, MP=90`, `CD1=5940, CD2=11610`, Gundam `2303.393`, `[S1572(1), S1572(2), S1579(385421), S1572(385421)]`; Stage 3 (`+1200ms`): `3421.750, MP=100`, `CD1=4806, CD2=9909, CD10=8000`, Gundam `1947.416` + `385423` stun, `[S1572(1), S1572(2), S1579(385401), S1572(385401), S1572(385401)]`. R miss resets `CD10=8000` immediately.

## Tests added / run

- Added `server-go/internal/domain/tanks/aquaman_parity_test.go`:
  - `TestAquamanSpawnBasicCycleStealthRejectAndPiercing`
  - `TestAquamanQDashAbsorbLandWhirlpoolAndMoveEvents`
  - `TestAquamanSpaceChargeShieldDecayDecimalRadiusAndSummonExclusion`
  - `TestAquamanRThreeStageComboCDRAndExpiry`
  - `TestAquamanDeathRespawnShiftAllAndBorrowedE`
- Commands run after final edits:
  - `cd /opt/project/BangBang_Offline/server-go && gofmt -w internal/domain/tanks/aquaman.go internal/domain/tanks/aquaman_parity_test.go && go test -race -count=1 -v -run "Test.*Aquaman|TestGoldenDiffAll81M6Tanks" ./internal/domain/tanks/...` -> **PASS** (`ok github.com/bangbang/server-go/internal/domain/tanks 12.515s`; all 5 `TestAquaman*` tests + all 81 `TestGoldenDiffAll81M6Tanks/*` subtests passed).
  - `cd /opt/project/BangBang_Offline/server-go && go test -race -count=1 -v -run "TestGoldenDiffAllM2Scenarios/aquaman_10000110|TestReflectionAllM2TankStates" ./internal/domain/tanks/...` -> **PASS** (`ok github.com/bangbang/server-go/internal/domain/tanks 25.015s`).
  - `cd /opt/project/BangBang_Offline/server-go && go build ./internal/domain/tanks/...` -> **PASS** (exit 0).
  - `cd /opt/project/BangBang_Offline/server-go && go build ./...` -> **FAILED** on pre-existing/concurrent errors in unrelated package `internal/domain/modes` (`world_boss_npc.go` and `pk_runtime.go`).
