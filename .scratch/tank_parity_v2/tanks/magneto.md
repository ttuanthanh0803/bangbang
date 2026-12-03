# Tank Parity Review: magneto (`10000097`)

- **Tank Key**: `tank_magneto`
- **Tank ID**: `10000097`
- **Python Oracle**: `server/domain/actions/magneto_actions.py` (`MagnetoActions`)
- **Go Implementation**: `server-go/internal/domain/tanks/magneto.go` (`MagnetoBehavior`)
- **Go Tests**: `server-go/internal/domain/tanks/magneto_parity_test.go`
- **Cross-Repo References**:
  - `server/domain/battle/battle_runtime.py:25` (`SUPPORTED_TANKS`)
  - `server/domain/battle/borrowed_e_rules.py:25,282` (`magneto_hit` for Kakashi borrowed E — passive `372102`/`372103` excluded)
  - `server/domain/bots/bot_ai20.py` (`MAGNETO = 10000097`, E lift `372202`, Space `372301`)

---

## Function Parity Table

| Python (`MagnetoActions`) | Go (`MagnetoBehavior`) | Status | Notes |
|---|---|---|---|
| `SLOTS = {0: 372100, 1: 372201, 2: 372301, 10: 372401}` | `magnetoSlots` | `match` | Exact slot-to-skill mapping |
| `__init__` (`self.ready = None`) | `newMagnetoBehavior` (`ready: nil`), `IsReady`, `HandlesSlot0Cast` | `match` | |
| `_cooldown(slot)` | `CooldownPacket` | `match` | `<IBbQQI` (26B), `count=-1`, raw `CooldownEnd(slot)` |
| `on_spawn(now)` | `OnSpawn`, `syncCooldownSlots` | `match` | Clears `ready`, initializes slots, applies `372101` |
| `blocked(action, now)` | `Blocked` | `match` | Blocks all actions while `ready != nil` |
| `_speed(now)` | `SpeedOverride` | `match` | Returns `0, true` while `ready != nil` |
| `interrupt(now)` | `Interrupt` | `match` | Clears `ready`, emits `S1583 (self.ID, 372401)`, `SyncSpeed` |
| `update(now)` | `Update` | `match` | Calls `Interrupt` if `ready != nil && SkillSealed(10)` |
| `_skill_hit(target, raw, now, gen, school)` | `skillHit` | `match` | Applies `372102` + `372103` when `HPLoss > 0 && Alive && Generation == gen` |
| `_area_targets(pos, radius, now)` | `areaTargets` | `match` | `areaEnemyTargets` + `WaterWallRects` `RectContact(..., 0)` LOS check |
| `_object(template, pos, now, duration)` | `spawnObj` | `diff` (cosmetic) | Callers pass absolute `dueMS` into param named `dur`; rename param to `dueMS` |
| `_event('magneto_visual_remove')` | `spawnObj(..., destroyed=true)` | `match` | Removes `372403` at +100ms with `destroyed=true` (`Removed` vector) |
| `_event('magneto_e_lift')` | `Cast` slot 1 queue `+700` | `match` | Applies `372202`; if present, marks `lifted` and applies `372204` (1500ms) |
| `_event('magneto_e_land')` | `Cast` slot 1 queue `+1500` | `diff` | Splash filter checked only `!other.IsNPC` instead of `!isMagnetoNPC(other)` (misses `IsSummon`/`NPCTemplateID`/`IsMapObject`) |
| `_event('magneto_r_ready')` | `Cast` slot 10 queue `+300` | `match` | Checks `ready == cast`, alive & unsealed, spawns `372403` (100ms destroyed) + `372401` (700ms) + `372402` (1300ms) |
| `_event('magneto_r_hit')` | `Cast` slot 10 hit queues | `match` | `1.24x` energy on `372401` (records `hits`), `1.83x` energy + `0.1*MaxHP` true on `372402` if in `hits` |
| `_event('magneto_storm')` | `Cast` slot 2 tick queues | `diff` | (1) Checked only `ac.IsNPC`, missing `IsSummon`/`NPCTemplateID`/`IsMapObject`; (2) Checked `ac.UntargetableFlag` instead of `ac.IsUntargetable(ar, dueMS)`, letting Space hit vanished enemies (`Wukong`/`Hades`/`Pegasus`/`Kirito`) |
| `cast(slot, start, dest, target_id, now)` | `Cast` | `diff` (minor) | Slot 0 passed `FireIntervalMS` through `SkillCooldown(..., 0)` (no-op for slot 0, cleaner to use `FireIntervalMS` directly) |

---

## Go-vs-Python Findings

### High
1. **`magneto_storm` targets vanished enemies (`ac.UntargetableFlag` vs `ac.IsUntargetable`)** — `server-go/internal/domain/tanks/magneto.go:317-320`
   - Python (`magneto_actions.py:170`) checks `not a.info.get('untargetable', False) or 26 in a.buff_types(now)`.
   - In Python, vanish kits (`Wukong` R, `Hades` R, `Pegasus` R, `Kirito` E/R, `Panther` R) set `info['untargetable'] = True` without buff type `26`, so `magneto_storm` skips them. Invisible/stealth kits (`Assassin`, `Pea`, `Sniper`, `Joker`, `DarkKnight`, `NightWing`, `StoneGod` burrow, `Kakashi` 330131, `GuildStealth` 510501, `Fog` 358902) all have buff type `26`, so `magneto_storm` still hits them.
   - In Go, `Wukong`, `Hades`, `Pegasus`, and `Kirito` implement `Behavior.IsUntargetable` instead of setting `UntargetableFlag`. Checking `ac.UntargetableFlag && !hasReveal` in `magneto.go` fails to skip those vanished enemies, adding them to `targets` and `closeTgts` (wasting the RNG `enhanced` selection) and applying `372306`/`372316` buffs to them.
   - **Fix**: Check `_, hasInvis26 := ac.BuffTypes(ar, dueMS)[26]; if ac.IsUntargetable(ar, dueMS) && !hasInvis26 { continue }`.

2. **`magneto_storm` includes summons / map objects (`ac.IsNPC` vs `info.get('npc_template')`)** — `server-go/internal/domain/tanks/magneto.go:314`
   - Python (`magneto_actions.py:168`) excludes all entities with `a.info.get('npc_template')`, which covers all summons (`noel`, `pumpkin`, `kakashi`, `strange`, `timegoddess`, `simayi`, `sasuke`, `joker`, `kurumi`, `minion`, `hulu`), map objects, robos, and PvE NPCs.
   - In Go, several summons (`noel.go:462`, `pumpkin.go:230`, `kakashi.go:669`) are spawned with `IsSummon: true` and `IsNPC: false`. Checking only `ac.IsNPC` causes `magneto_storm` to hit enemy summons and include them in `closeTgts` for random `enhanced` selection.
   - **Fix**: Exclude `isMagnetoNPC(ac)` (`ac.IsNPC || ac.IsSummon || ac.IsMapObject || ac.NPCTemplateID != 0 || ac.IsBase || ac.IsRobo`).

3. **`magneto_e_land` splash includes summons / map objects (`!other.IsNPC` vs `not other.info.get('npc_template')`)** — `server-go/internal/domain/tanks/magneto.go:284`
   - Python (`magneto_actions.py:104`) checks `if not other.info.get('npc_template'):` before adding splash targets around lifted victims.
   - Checking only `!other.IsNPC` in Go allows enemy summons (`IsSummon: true, IsNPC: false`) or `NPCTemplateID != 0` actors within 108px of a landing target to take `1.9x` splash damage and `372207` stun.
   - **Fix**: Use `!isMagnetoNPC(other) && !seen[other.ID]`.

### Low
4. **Slot 0 cooldown calls `SkillCooldown(..., 0)` unnecessarily** — `server-go/internal/domain/tanks/magneto.go:152`
   - Python uses `self.fire_interval(now)` directly for `slot == 0`. Change Go to `cd = self.FireIntervalMS(a, nowMS)`.
5. **Misleading parameter/variable names (`dur` -> `dueMS`, `hasReveal` -> `hasInvis26`)** — `server-go/internal/domain/tanks/magneto.go:125,317`
   - Rename `spawnObj`'s `dur` to `dueMS` (all callers pass absolute timestamps) and `hasReveal` to `hasInvis26` (EffectType 26 is invisibility, not reveal 32).

---

## Fixes Applied

Applied in `server-go/internal/domain/tanks/magneto.go` and regression tests added in `server-go/internal/domain/tanks/magneto_parity_test.go` (`gofmt -l` clean on both files):

- Added `isMagnetoNPC(ac *arena.TankActor) bool` helper checking `ac.IsNPC || ac.IsSummon || ac.IsMapObject || ac.NPCTemplateID != 0 || ac.IsBase || ac.IsRobo`.
- Updated `magneto_e_land` splash filter to `!isMagnetoNPC(other) && !seen[other.ID]`.
- Updated `magneto_storm` target filter to exclude `isMagnetoNPC(ac)` and check `ac.IsUntargetable(ar, dueMS) && !hasInvis26`.
- Simplified slot 0 cooldown to `self.FireIntervalMS(a, nowMS)` and renamed `dur` -> `dueMS`, `hasReveal` -> `hasInvis26`.
- Added parity tests: `TestMagnetoBasicAttackAndPassiveExclusion`, `TestMagnetoELiftLandSplashSummonExclusionAndCCImmune`, `TestMagnetoRWindupInterruptPairedTrueDamageAndShiftAll`, and `TestMagnetoSpaceStormGlobalInvisHitVanishAndSummonSkip`.
- Note on test execution: `TestMagnetoBehaviorCapabilitiesCrystalCDRAndSpeedOverride`, `TestMagnetoBasicAttackAndPassiveExclusion`, and `TestMagnetoRWindupInterruptPairedTrueDamageAndShiftAll` passed directly; after adjusting test-fixture coordinates/tank ID (`10000096`) in `magneto_parity_test.go`, `go test -v ./internal/domain/tanks -run TestMagneto` hit an unrelated parallel-batch package compile conflict (`pumpkin.go:856` / `kurumi.go:31` `cloneDec` redeclaration). Central batch verification will run once all parallel tank edits settle.

---

## Shared-File Issues (Deferred to Phase 3)

1. **`server-go/internal/pycompat/mt19937.go:135` (`PythonRandom.Intn`)**: Uses `int(r.Float64() * float64(n))` whereas CPython 3 `random.choice(seq)` uses `_randbelow(len(seq))` (`getrandbits`). When `len(close) > 1` in `magneto_storm`, Go and Python will consume different MT19937 bits and may pick different `enhanced` targets under the same seed.
2. **`server-go/internal/domain/arena/arena.go:570` (`SpawnSummon`) & tank summon callers (`noel.go`, `pumpkin.go`, `kakashi.go`)**: `SpawnSummon` sets `IsSummon: true` without setting `IsNPC: true` or `NPCTemplateID`, unlike Python where all summons set `info['npc_template']`. Mitigated locally in `magneto.go` via `isMagnetoNPC`.

---

## Known Python Bugs (ADR-0005)

- No dedicated Magneto action bugs identified; faithful edge-case ports preserved:
  - In `magneto_e_land`, enemies in `cast['targets']` that resisted `372202` lift (e.g. CC-immune) remain in `direct`/`victims` and still take `1.9x` energy damage at landing without creating a splash zone or receiving `372207` stun.
  - In `magneto_storm`, `Kakashi` (`vanish`) and `StoneGod` (`attach`) in Python do not set `info['untargetable']` (overriding `is_untargetable()` instead), whereas `Wukong`/`Hades`/`Pegasus`/`Kirito`/`Panther` set `info['untargetable'] = True`. In Go, all vanish kits use `IsUntargetable`, so `ac.IsUntargetable && !hasInvis26` handles vanish consistently across Go kits.

---

## Skill Description vs Python Discrepancies

1. **`[372301] 磁能风暴` (Space) Enhanced Damage (`500%` vs `150%`)**:
   - `SkillTemplate_table.xml` `szDesc`: "每次造成25%的能量伤害，每次都会对靠近万磁王身边一名随机单位造成500%额外伤害" (literally "500% extra damage").
   - Python (`magneto_actions.py:180`): deals `cast['power'] * D('1.5')` total energy damage (`25% + 500% * 25% = 150%`), not `525%` (`25% + 500%`). Go matches Python (`"1.5"`).
2. **`[372401] 金属轰炸` (R) Paired-Hit Bonus School (Energy vs True)**:
   - `SkillTemplate_table.xml` `szDesc`: "若同时被两根钢筋命中则将造成外的能量伤害效果为目标生命上限10%" (says "energy damage"), while `szDesc2` says "第二次造成额外真实伤害" ("extra true damage").
   - Python (`magneto_actions.py:152`): deals `target.max_hp * D('.1')` with `school='true'`. Go matches Python (`combatmath.SchoolTrue`).
3. **`[372204]` Buff Duration (`1100ms` vs `1500ms`)**:
   - `BuffTemplate_table.xml` `372204`: `iPersistTime='1100'`, `nRemoveEffect='372207'`.
   - Python (`magneto_actions.py:83-84`): explicitly passes `duration=1500` and triggers landing/stun via `magneto_e_land` at `+1500ms`. Go matches Python (`1500ms`).
