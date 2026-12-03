# Parity Review: sontinh (`tank_sontinh`, `10000051`, `SonTinhActions`)

- **Python Oracle**: `server/domain/actions/sontinh_actions.py`
- **Go Implementation**: `server-go/internal/domain/tanks/sontinh.go`
- **Go Tests**: `server-go/internal/domain/tanks/sontinh_parity_test.go`
- **Shared Cross-References**: `server/domain/battle/tank_actions.py`, `server/domain/battle/battle_runtime.py`, `server/domain/battle/kakashi_borrowing.py`, `server/domain/battle/borrowed_e_rules.py`, `server/domain/bots/bot_ai11.py`, `server-go/internal/domain/arena/actor.go`, `server-go/internal/domain/arena/arena.go`, `server-go/internal/domain/arena/packets.go`, `server-go/internal/domain/tanks/kit_helpers.go`

---

## Function Parity Table

| Python (`SonTinhActions`) | Go (`SonTinhBehavior`) | Status | Notes |
|---|---|---|---|
| `SLOTS`, `RAGE`, `FORM` | `sontinhSlots`, `sontinhRage`, `sontinhFormBuffs` | `match` | Identical IDs (`326100, 326201, 326301, 326401`; rage `326201..326205`; form `326301..326322`) |
| `__init__` | `NewSonTinhBehavior` | `match` | Initializes `ready`, `form`, `rageUntil`, `curses`; Go adds `formEnd` `arena.Deadline` |
| — (implicit Python heap shift) | `ShiftDeadlines` + `OnSpawn` `RegisterDeadline` | `diff` | **CRITICAL**: Both `RegisterDeadline` and `ShiftDeadlines` shift `formEnd` and `rageUntil` -> double-shifted on `ShiftAll` |
| `_cooldown` | `CooldownPacket`, `emitCD` | `diff` | **LOW**: `emitCD` suppresses whenever `a.ActiveCaster == self` instead of `!changed && slot == a.CurrentSlot && a.DamageContextID != 0` |
| `_slots` | `emitSlots` | `match` | Emits `changed=true` (1579 if ID==1) then `changed=false` (1572) for slots 0 and 2 |
| `on_spawn` | `OnSpawn` | `diff` | **LOW**: `for s, sk := range sontinhSlots` iterates Go map; minor non-determinism if slots missing |
| `blocked` | `Blocked` | `match` | Blocks when `BaseBehavior.Blocked` or `ready != nil` or `form.phase == "gathering"` |
| `_speed` | `SpeedOverride` | `match` | Returns `0, true` when `ready != nil` or `form.phase == "gathering"` |
| `is_untargetable` (`info['untargetable']`) | `IsUntargetable` | `match` | Untargetable during `form.phase == "gathering"`; `IsAreaTargetable` also returns false |
| `interrupt` | `Interrupt` | `match` | Ends rage if `!self.Alive`; clears `ready`, sets 30s CDR on slot 2, emits `S1583` (`326301`/`326331`) + `emitCD` |
| `_end_form` | `endForm` | `diff` | **HIGH**: Missing `self.DeathFloor = 0` cleanup (paired with missing `DeathFloor = 1` in `son_ready`) |
| `commit_hp` | `OnBeforeCommitHP` | `diff` | **HIGH**: Gathering phase used `OnBeforeCommitHP` clamp instead of `DeathFloor = 1`; active phase calls `endForm` cleanly but outer `CommitHP` still runs once more (`shared_issues`) |
| `_end_rage` | `endRage` | `match` | Clears `rageUntil`, sets slot 1 CDR `8000`, removes `RAGE`, applies `326211`, emits slot 1 CD |
| `on_death` | `OnDeath` | `match` | Clears `t.ready = nil` |
| `on_target_death` | `OnTargetDeath` | `match` | Deletes matching `curses` entries where `c.targetID == target.ID` |
| `_fire` | `fire` | `diff` | **MEDIUM**: Used `Context: shared` instead of `SharedHits: shared`, failing to suppress `EnhanceGuildExtraShots` / `enhanceMapAmmoShot` during rage |
| `_hit` | `hitTarget` | `diff` | **MEDIUM**: Missing `SkillID`, `BulletID`, `AttackerAP`, `SourceGeneration`, `HasSourceGen`, `Reflected` on `DamageOptions` |
| `_flight` | `HandleFlight` | `diff` | **HIGH**: Missing `ProjectileBlockedInArena` check, `CheckAbsorbed` placed post-contact instead of pre-contact |
| `_event` (`son_rage_end`, `son_ready`, `son_land`, `son_form`, `son_form_end`, `son_curse_area`, `son_petrify`, `son_curse_end`) | Inline `a.Queue` closures in `Cast` | `diff` | **HIGH/MEDIUM**: `son_ready` missing `cur.DeathFloor = 1` and `emitMoveScene` omits `Direction: 8` breaking `ImmediatePositions`; `son_form` missing `c3.DeathFloor = 0` |
| `cast` | `Cast` | `match` | Guards, slot 1 rage, slot 0 normal/stone ready + `326351` object, slot 2 clamp 480 + blink + `ready`, slot 10 clamp 480 + `326401` object + 1000ms curse area |

---

## Go-vs-Python Findings

### Critical
1. **Double-shifting `formEnd` and `rageUntil` on `Arena.ShiftAll` (`sontinh.go:62-65, 107`)**
   - `OnSpawn` registers `&t.formEnd` and `&t.rageUntil` with `a.RegisterDeadline(...)`, while `SonTinhBehavior` also implements `ShiftDeadlines(deltaMS)`.
   - `Arena.ShiftAll` (`arena.go:982, 990`) invokes BOTH `a.Deadlines.ShiftAll(deltaMS)` and `actor.ShiftDeadlines(deltaMS)`, shifting both deadlines by `2 * deltaMS` while `a.pending` only shifts by `1 * deltaMS`.
   - Consequence: After any pause/resume (`ShiftAll`), `t.rageUntil.AtMS == dueMS` in the `son_rage_end` timer check (`sontinh.go:357`) is always `false`, so `endRage` never fires and Son Tinh stays in rage indefinitely.

### High
2. **Missing `ProjectileBlockedInArena` and misplaced `CheckAbsorbed` in `HandleFlight` (`sontinh.go:298-303`)**
   - `HandleFlight` does not call `self.ProjectileBlockedInArena(a, best, proj.Basic, nowMS)`, so Daredevil dodge (`10000115`) and projectile-blocking buffs (`332206`, `323401`, `382121`, `334212`, `341401`, `318402`) fail to block Son Tinh's `326100` spears and `326331` boulders.
   - `a.CheckAbsorbed` is called inside `if best != nil && (!hasWall || bestF < wallFrac)` instead of pre-contact (before the actor/wall contact check, matching `actor.go:3169`), preventing wide absorbers (e.g. Aquaman 96px dash shield) from absorbing projectiles before body contact.

3. **Missing `DeathFloor = 1` during Mountain God gathering phase (`sontinh.go:185-188, 413, 440, 165`)**
   - Python sets `self.info['death_floor'] = 1` in `son_ready` and pops it in `son_form` and `_end_form`.
   - Go omitted `cur.DeathFloor = 1` and instead clamped `hp <= 0` in `OnBeforeCommitHP`.
   - Because `ApplyDamage` in `Damage()` reads `target.DeathFloor` (`actor.go:2632`), omitting it causes lethal hits during `gathering` to report `res.HPLoss = HP` (1 extra HP of lifesteal) and `res.Killed = true` (wrong `HitOutcome.Killed` and `PreventLethalHit` trigger).

### Medium
4. **Missing `SharedHits` on `ShootOptions` during rage scatter (`sontinh.go:236`)**
   - `fire()` sets `Context: shared` instead of `SharedHits: shared` (`map[arena.ActorGenKey]struct{}`).
   - Because `opts.SharedHits == nil`, `TankActor.Shoot` (`actor.go:2937, 2950`) erroneously allows `EnhanceGuildExtraShots` and `enhanceMapAmmoShot` during rage scatter, unlike Python (`shared_hits=shared if rage else None`).

5. **Missing `DamageOptions` metadata in `hitTarget` (`sontinh.go:256-270`)**
   - `hitTarget` omits `SkillID: proj.SkillTemplate`, `BulletID: proj.ID`, `AttackerAP: proj.AttackerAP`, `SourceGeneration: proj.SourceGeneration`, `HasSourceGen: true`, `Reflected: proj.Reflected`.
   - Omitting `SourceGeneration` / `HasSourceGen` causes `Damage` (`actor.go:2712-2714, 2755`) to use `self.Generation` instead of `proj.SourceGeneration` if Son Tinh died and respawned while the projectile was in flight.

6. **`emitMoveScene` omits `Direction: 8` on Mountain God blink (`sontinh.go:417`)**
   - `kit_helpers.go:emitMoveScene` leaves `Direction: 0` instead of `8`, so `arena.ImmediatePositions` (`packets.go:1131`) does not convert the `kind=5` teleport into `S1554` (`EncodeStopMove`).

### Low
7. **`emitCD` suppresses cooldown updates whenever `a.ActiveCaster == self` (`sontinh.go:86`)**
   - Should guard only `!changed && slot == a.CurrentSlot && a.DamageContextID != 0` so `emitSlots` cannot be suppressed if `endForm` or `Interrupt` were ever triggered synchronously during a cast.

8. **Map iteration order in `OnSpawn` (`sontinh.go:109`)**
   - `for s, sk := range sontinhSlots` iterates a Go map; iterate deterministic slice `[]int{0, 1, 2, 10}` instead.

---

## Fixes Applied

1. **Removed duplicate `ShiftDeadlines` (`sontinh.go`)**: Deleted `SonTinhBehavior.ShiftDeadlines` since `OnSpawn` already registers `&t.formEnd` and `&t.rageUntil` with `a.RegisterDeadline`, preventing `Arena.ShiftAll` from double-shifting them.
2. **Added `ProjectileBlockedInArena` & pre-contact `CheckAbsorbed` (`sontinh.go:HandleFlight`)**: Moved `a.CheckAbsorbed(...)` before actor/wall contact resolution (matching `actor.go:3169`), and added `self.ProjectileBlockedInArena(a, best, proj.Basic, nowMS)` inside the contact branch (emitting `ExpiredBullets` when blocked, matching `sontinh_actions.py:184-185`). Also guarded `proj.Finish.AtMS - proj.Begin.AtMS` with `max64(1, ...)`.
3. **Added `DeathFloor = 1` lifecycle (`sontinh.go:Cast`, `endForm`, `OnBeforeCommitHP`)**: Set `cur.DeathFloor = 1` in `son_ready` and cleared `DeathFloor = 0` in `son_form` and `endForm`; removed the `gathering` clamp workaround from `OnBeforeCommitHP` so `Damage()` computes exact `HP - 1` loss and `Killed == false`.
4. **Used `ShootOptions.SharedHits` (`sontinh.go:fire`, `hitTarget`)**: Switched rage volley deduplication from `Context` to `SharedHits: map[arena.ActorGenKey]struct{}` so `TankActor.Shoot` properly suppresses `EnhanceGuildExtraShots` and `enhanceMapAmmoShot` during rage scatter, and added `proj.HasHit`/`proj.RecordHit` fallback when `SharedHits == nil`.
5. **Populated full `DamageOptions` metadata (`sontinh.go:hitTarget`)**: Added `SkillID`, `BulletID`, `AttackerAP`, `SourceGeneration`, `HasSourceGen: true`, and `Reflected` to both primary and 3% missing-HP bonus `Damage` calls.
6. **Fixed `Direction: 8` on Mountain God teleport (`sontinh.go:Cast`)**: Emitted `arena.MoveEvent{..., Direction: 8, Kind: 5}` directly in `son_ready` so `arena.ImmediatePositions` converts it into `S1554`.
7. **Narrowed `emitCD` suppression & deterministic `OnSpawn` (`sontinh.go:emitCD`, `OnSpawn`)**: Guarded `emitCD` on `a.ActiveCaster == self && !changed && slot == a.CurrentSlot && a.DamageContextID != 0`, and iterated `[]int{0, 1, 2, 10}` deterministically in `OnSpawn`.
8. **Added regression tests (`server-go/internal/domain/tanks/sontinh_parity_test.go`)**: Added `TestSonTinhParityRageScatterSharedHitsAndShiftAll`, `TestSonTinhParityMountainGodLifecycleDeathFloorAndFormDeath`, and `TestSonTinhParityCurseCleanseAndProjectileBlockAbsorb`.
   - Verification note: `gofmt -w` and `go build ./internal/domain/tanks` succeeded cleanly; `go test -v ./internal/domain/tanks -run TestSonTinhParity` and `go vet ./internal/domain/tanks` could not link/vet `tanks_test` due to sibling mid-edit files (`spider_parity_test.go`, `sniper_parity_test.go`) in the parallel batch.

---

## Shared-File Issues (Deferred to Phase 3)

1. **`kit_helpers.go:emitMoveScene` omits `Direction: 8`**: `arena.MoveEvent` created in `emitMoveScene` (`kit_helpers.go:52-60`) leaves `Direction: 0`, whereas Python `combat_protocol.move_event` packs `direction = 8`. As a result, `arena.ImmediatePositions` (`packets.go:1131`) fails to convert `kind=5, speed=0` snaps to `S1554`. Workaround in `sontinh.go`: append `arena.MoveEvent{..., Direction: 8, Kind: 5}` directly.
2. **`actor.go:CommitHP` / `OnBeforeCommitHP` contract (`actor.go:1977-2024`)**: `TankBehavior` provides `OnBeforeCommitHP` (pre-clamp inside `CommitHP`) rather than an override of `CommitHP`. When `OnBeforeCommitHP` invokes `endForm` (which calls `self.CommitHP(savedHP)`), the outer `CommitHP` runs a second time with `before == savedHP` (zero `delta`, so no duplicate `S1605`, but emits a duplicate `SceneUpdate.HP` `ValueEvent` and invokes `a.onActorHP` twice, and `Damage()` returns `Killed: true`).
3. **`actor.go:executeCast` emits `CooldownPacket` unconditionally (`actor.go:3543-3545`)**: In Python `sontinh_actions.py`, `cast` only emits `_cooldown(10)` (not for slots 0, 1, 2), whereas Go `executeCast` emits `CooldownPacket` whenever `castEmitted` is true.

---

## Known Python Bugs (ADR-0005)

1. **Curse end does not verify `source_generation` (`sontinh_actions.py:305-321`)**: `curse` records `source_generation=cast['generation']`, but `son_petrify` and `son_curse_end` never check `self.generation == curse['source_generation']` or pass `source_generation` to `self.damage(...)`. Faithfully preserved in Go.
2. **Unfiltered target checks in AoE and projectiles (`sontinh_actions.py:174-194, 251-258, 281-287`)**: `_flight`, `son_land`, and `son_curse_area` filter only by `target.alive and target.camp != self.camp` (skipping `is_area_targetable()` / `is_untargetable()`, so stealthed enemies are hit; `in_stasis()` is still blocked inside `damage`/`_buff`). Faithfully preserved in Go.
3. **3% missing-HP passive bonus triggers separate basic-attack hit (`sontinh_actions.py:156-161`)**: The bonus damage is dispatched as a second `self.damage(..., basic=True, ignore_armor=True, lifesteal=steal)` call, triggering a separate crystal crit check and `on_basic_damage` / `on_damage` hooks. Faithfully preserved in Go.

---

## Skill Description vs Python Discrepancies

1. **`[326301]` / `[326371]` Mountain God landing & duration timing**:
   - XML says "消失1秒后...降临" (vanish 1s then land), followed by 12s Mountain God form.
   - Python has `100ms` ready windup (`son_ready`), `1000ms` vanish until landing damage/stun (`son_land`), `1600ms` landing animation until active form (`son_form`, matching `BuffTemplate 326304/326305` `iPersistTime=2600`), and `12000ms` active form (`son_form_end`, matching `326301/326306/326307/326308` `iPersistTime=14600`).
2. **`[326301]` vs `[326371]` boulder damage & passive interaction**:
   - `[326301]` XML says `100%` physical damage (ignoring armor) and omits the 25% AS/MS penalty from its main description (shown in `szDesc2`), while `[326371]` XML says `125%` physical damage and mentions the 25% AS/MS penalty.
   - Python uses `100%` AD (`power`, matching `[326301]` and `EffectTemplate 326331` `fAddVal=1`), applies `-25%` AS/MS (`326309`/`326310`) only during the 12s active phase, and still applies passive `326101`'s `1.5x` projectile speed, `3%` missing-HP bonus, and `25%` lifesteal (even though `raw` is `1.0 * power` instead of `1.5 * power`).
3. **`[326301]` / `[326371]` 75% building damage reduction**:
   - XML states "山神对建筑造成的伤害降低75%" (`EffectTemplate 326311` and `326331` have `nBuildingAmend=25`).
   - Python `sontinh_actions.py` does not implement any building damage reduction.
4. **`[326301]` Separate Mountain God HP pool**:
   - XML does not mention resetting HP to `max_hp` on vanish and restoring `saved_hp` on form end or lethal form damage; Python implements this explicitly (`_end_form`, `commit_hp`).
5. **`BuffTemplate 326332` and `326411` description vs `iPersistTime`**:
   - `326332` `szBuffDesc` says `减速1.5秒`, while `iPersistTime=1000` (1s, matching `[326301]`).
   - `326411` `szBuffDesc` says `持续2秒`, while `iPersistTime=500` (0.5s, matching the 3s total curse window `2500ms + 500ms`).
