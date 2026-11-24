# Tank Parity Review: `tank_apocalypse` (`10000072` — Apocalypse / Thiên Khải)

- **Oracle (read-only)**: `server/domain/actions/apocalypse_actions.py` (`ApocalypseActions`)
- **Go target**: `server-go/internal/domain/tanks/apocalypse.go` (`ApocalypseBehavior`)
- **Dedicated parity tests**: `server-go/internal/domain/tanks/apocalypse_parity_test.go`
- **Recommended status**: `in_review` (all `apocalypse.go` parity fixes and `apocalypse_parity_test.go` E2E tests written and formatted; blocked on pre-existing shared-core compile error in `server-go/internal/domain/arena/actor.go:250, 1339, 2502` preventing `go build ./...` / `go test` execution)

---

## Findings

All parity discrepancies inside `server-go/internal/domain/tanks/apocalypse.go` identified across the 4-layer audit were fixed:

1. **[high] Missing `HandlesSlot0Cast() bool` caused `TankActor.executeCast` fallback on rejected slot-0 casts**
   - Python (`apocalypse_actions.py:234-242`, `tank_actions.py:1898-1911`): `ApocalypseActions.cast(0)` returns `[]` on rejection (`start == dest`, `blocked`, `skill_sealed`, or on cooldown) without setting `cooldowns[0]`, clearing `pk_safe_until`, or stripping stealth (`358902` / `30105` / `510501`).
   - Go bug (`apocalypse.go`, `actor.go:3267-3287`): `ApocalypseBehavior` lacked `HandlesSlot0Cast() bool`, so when `Cast` returned `false` off-cooldown (e.g., `start == dest` or `Blocked`/`SkillSealed`), `TankActor.executeCast` fell into the default slot-0 fallback, setting slot-0 cooldown, emitting `S1572`, clearing `PKSafeUntil`, and breaking stealth `510501`/`358902`/`30105`.
   - Go fix: Added `HandlesSlot0Cast() bool { return true }` (`apocalypse.go:42`).

2. **[high] `Cast` called `startSlotCooldown`, bypassing `self.SkillCooldown` CDR and emitting extra `S1579` + duplicate `S1572` packets**
   - Python (`apocalypse_actions.py:30-34, 244-246, 275, 290`): Uses `self.skill_cooldown(base, slot)` (applying Crystal/Military/BattleLevel CDR on slots `1, 2, 10` while exempting slot `0`) and emits exactly one `S1572` (`_cooldown(slot)` with `changed=False`), never `S1579`.
   - Go bug (`apocalypse.go:240`, `factory.go:77-84`, `actor.go:3252`): `startSlotCooldown` used `skillCooldown(a, baseCD)` (passing `slot = -1` for non-0 slots and bypassing actor CDR when `ActiveCaster` is unset/borrowed) AND emitted both `S1579` (`changed=true`) and `S1572` (`changed=false`), followed by a second `S1572` from `executeCast`'s `CooldownPacket` call (3 packets instead of 1 `S1572`).
   - Go fix: Updated `Cast` to compute `self.SetCooldown(slot, skillID, nowMS+self.SkillCooldown(a, baseCD, slot))` (`apocalypse.go:279`) and emit a single `S1572` via `emitCooldownSlot(..., false)` only when `!ap.borrowed && (a.ActiveCaster != self || a.CurrentSlot != slot || a.DamageContextID == 0)` (`apocalypse.go:276, 323-325, 423-425`).

3. **[high] E (`346201`) strip collision used `stripEnemyTargets` (`216px`-wide capsule) instead of Python `in_strip(..., 480, 72)` (`72px`-wide exact rectangle)**
   - Python (`apocalypse_actions.py:180-183`, `melee_common.py:98-106`): Iterates `enemies(self, area=True)` and evaluates `in_strip(target.position_at(now), start, dest, 480, 72)` inside the loop (`0 <= along <= 480`, `|side| <= 36`, exact point-in-rectangle without `+36px` capsule padding).
   - Go bug (`apocalypse.go:312`, `kit_helpers.go:158`): Called `stripEnemyTargets(ar, cur, curStart, cast.dest, 480, 72, dueMS)`, which calls `StripHitCircleDistance(..., 480, 72) <= 36.0` — accepting enemies up to `108px` perpendicular (`216px` wide) and `36px` behind `curStart` / `516px` ahead, and pre-filtering before the damage loop.
   - Go fix: Replaced with `areaEnemyTargets(ar, cur, curStart, -1, dueMS)` and per-target `geometry.InStrip(tgt.PositionAt(dueMS), curStart, cast.dest, 480, 72)` inside the loop (`apocalypse.go:363-372`), and likewise moved `geometry.InCone(tgt.PositionAt(dueMS), curStart, cast.dest, 168, 30)` inside the slot-10 loop (`apocalypse.go:375-376`).

4. **[high] Lacked `BorrowableBehavior` (`SetBorrowedMode`) isolation for Kakashi (`10000055`) borrowed E**
   - Python (`borrowed_e.py:137-139, 207-209`): When Kakashi borrows `10000072` E, `_cooldown` routes to Kakashi's borrowed slot (`330201` on finish) and `_buff` blocks `(346131, 346132)` when `apoc_cast` executes 100ms later, while still applying `346204` (`+50%` speed).
   - Go bug (`apocalypse.go`, `kakashi.go:748-750`): `ApocalypseBehavior` lacked `SetBorrowedMode(bool)`, causing `apoc_cast` at `+100ms` (outside `endDonorRun`'s synchronous snapshot) to apply `346131`/`346132` (+50% ASPD) onto Kakashi and `Cast` to emit `346201` cooldown packets.
   - Go fix: Added `borrowed bool` + `SetBorrowedMode(borrowed bool)` (`apocalypse.go:31, 48-50`), gated `346131`/`346132` + `burstCount` in `apoc_cast` (`apocalypse.go:354-357`), suppressed Apocalypse cooldown emission in `Cast` when `ap.borrowed` (`apocalypse.go:276`), and guarded `OnSpawn`/`OnDamage` when `ap.borrowed` (`apocalypse.go:65-67, 117`).

5. **[high] Space (`346301`) `HandleFlight` ran `CheckAbsorbed` only after `bestTgt != nil`, omitted `ProjectileBlockedInArena` (Daredevil dodge) and water-wall interception, and pre-filtered AoE targets**
   - Python (`battle_runtime.py:446-477, 571-592`, `apocalypse_actions.py:114-128`, `tank_actions.py:285-301`): Checks `_aquaman_absorbs` (`96px`) before `actor_contact`, checks `_water_blocked_flight` against temporary water walls, checks `self.projectile_blocked(target, now)` (including Daredevil dodge), and evaluates `math.dist(pos, enemy.position_at(now)) <= 120` inside the `enemies(self, area=True)` loop.
   - Go bug (`apocalypse.go:181-208`): Checked `a.CheckAbsorbed` only inside `if bestTgt != nil` (skipping Aquaman Q `96px` absorb), called `self.ProjectileBlocked` instead of `self.ProjectileBlockedInArena` (skipping Daredevil `DodgeProjectile`), omitted `a.WaterWallRects`, and pre-filtered `areaEnemyTargets(..., 120)` before the damage loop.
   - Go fix: Set `proj.Pos = end`, moved `a.CheckAbsorbed` before actor contact, checked `a.WaterWallRects(nowMS)` against `[start, end]` when no earlier actor contact occurs, switched to `self.ProjectileBlockedInArena(a, bestTgt, proj.Basic, nowMS)`, and checked `geometry.Dist(pos, tgt.PositionAt(nowMS)) <= 120` inside `areaEnemyTargets(a, self, pos, -1, nowMS)` (`apocalypse.go:178-246`).

6. **[medium] R (`346401`) cone knockback emitted duplicate `MoveEvent`s with `Direction: 0` instead of a single `Direction: 8` `MoveEvent`**
   - Python (`apocalypse_actions.py:195-199`, `combat_protocol.py:32-33`): `_set_motion(..., kind=1)` updates motion without emitting a `MoveEvent`, then emits one `move_event(target.motion[1], 720, 1, owner=target.id)` with `Direction: 8` and `Dest = target.motion[1]`.
   - Go bug (`apocalypse.go:325-329`, `kit_helpers.go:52-60`): Passed `dir=0` to `SetMotion` (emitting an extra `Direction: 0` `MoveEvent` at `pos`) and called `emitMoveScene` (emitting a second `Direction: 0` `MoveEvent` at `Dest`).
   - Go fix: Passed `dir=8` to `tgt.SetMotion` and emitted a single `arena.MoveEvent` with `Direction: 8, Kind: 1, Speed: 720` (`apocalypse.go:380-392`).

7. **[low] Ready-portal `IsReady()`, `PrepareDisplacement` `req.Start` fallback, `OnControl` fallback, `346301` float formatting, and `AttackerAP` forwarding**
   - Added `IsReady() bool { return ap.ready != nil }` (`apocalypse.go:45`) so `TankActor.IsChannelingOrReady()` (`actor.go:208`) blocks portal teleport during the 100ms windup (`map_portals.py:31`).
   - Preserved `req.Start` in `Cast` when `hadMotion` is false (`apocalypse.go:328-335`), matching Python `body if stopped else start`.
   - Added `buff.EffectType` fallback in `OnControl` (`apocalypse.go:107-110`), `strconv.FormatFloat(d, 'g', -1, 64)` in `346301` (`apocalypse.go:217`), and `AttackerAP`/`SkillID` on `346201`/`346301`/`346401` `DamageOptions` (`apocalypse.go:157-163, 238-242, 365-369`).

---

## Function map

| Python oracle (`server/domain/actions/apocalypse_actions.py`) | Go implementation (`server-go/internal/domain/tanks/apocalypse.go`) | Status |
|---|---|---|
| `SLOTS` (`L20`), `ApocalypseActions.__init__` (`L24-28`) | `apocalypseSlots` (`L16`), `ApocalypseBehavior` (`L28-35`), `newApocalypseBehavior` (`L37-39`) | Match |
| (slot 0 rejection guard in `tank_actions.handle`) | `HandlesSlot0Cast` (`L42`) | Match |
| (`map_portals.py:31` `ready` portal check) | `IsReady` (`L45`) | Match |
| (`borrowed_e.py:208` `10000072` borrow isolation) | `SetBorrowedMode` (`L48-50`) | Match |
| `_cooldown` (`L30-34`) | `CooldownPacket` (`L52-58`), `Cast` CD emission (`L276, L279, L323-325, L423-425`) | Match |
| `on_spawn` (`L36-43`) | `OnSpawn` (`L60-70`) | Match |
| `_event` `apoc_reload` (`L136-140`) | `queueReload` (`L72-82`) | Match |
| `blocked` (`L45-46`) | `Blocked` (`L84-86`) | Match |
| `_speed` (`L48-49`) | `Speed` (`L88-93`) | Match |
| `interrupt` (`L51-56`) | `Interrupt` (`L95-101`) | Match |
| `on_control` (`L58-64`) | `OnControl` (`L103-114`) | Match |
| `on_damage` (`L66-82`), `_event` `apoc_heal` (`L141-146`) | `OnDamage` (`L116-137`) | Match |
| `_pellet` (`L84-92`), `_flight` `346401` (`L95-96`) | `HandleFlight` `346401` branch (`L140-168`) | Match |
| `_flight` `346301` (`L97-133`) | `HandleFlight` `346301` branch (`L169-263`) | Match |
| `cast` (`L234-294`), `_event` `apoc_burst` (`L147-168`), `_event` `apoc_cast` (`L169-231`) | `Cast` (`L265-428`) | Match |

---

## Cross-package callers/callees audit

- **Factory & registry (`server-go/internal/domain/tanks/factory.go`)**: `10000072 -> newApocalypseBehavior(cat)` wired (`factory.go:114-115`). Note in shared `factory.go`: `stripEnemyTargets` (`factory.go:354`, `kit_helpers.go:158`) uses `StripHitCircleDistance <= 36.0` (capsule rather than rectangle) — bypassed in `apocalypse.go` by calling `geometry.InStrip` directly; `piercingStep` (`factory.go:421-427`) checks `a.WaterWallRects(nowMS)` even when `proj.ThroughWalls == true`, matching Python `battle_runtime.py:446-477` (`_water_blocked_flight`).
- **Core combat (`server-go/internal/domain/arena/actor.go`, `arena.go`, `crystal_combat.go`, `battle_levels.go`, `packets.go`)**:
  - **Core-layer build blocker (outside owned `apocalypse.go` scope)**: Uncommitted concurrent changes in `server-go/internal/domain/arena/actor.go` fail compilation (`internal/domain/arena/actor.go:250:31: undefined: dc`, `1339:16: undefined: decMulStr`, `2502:26: undefined: apdCmp`). Reported to coordinator; `actor.go` was left untouched per scope boundaries.
  - `TankActor.IsChannelingOrReady` (`actor.go:201-215`) detects `ApocalypseBehavior.IsReady()` during the 100ms windup (`map_portals.py:31`).
  - `TankActor.executeCast` (`actor.go:3248-3287`) invokes `HandlesSlot0Cast()`, `Cast()`, and `CooldownPacket()` so rejected slot-0 casts preserve stealth `358902`/`30105`/`510501` and accepted casts emit one `S1572`.
  - `TankActor.enhanceMapAmmoShot` (`actor.go:2711`) skips map-ammo duplication when `346121` or `346131` (`nEffectType=25`) is active, and skips `Proc: true` `apoc_burst` shots (`actor.go:2695`).
  - `Arena.ShiftAll` (`arena.go:904-918`) shifts `ap.passiveReadyAt` via `a.Deadlines`, active `queueReload`/`apoc_heal`/`apoc_burst`/`apoc_cast`/`object_expire` closures via `a.pending`, projectiles via `a.activeProjectiles`, and permanent `346101..346103` buffs safely at `math.MaxInt64` without overflow.
  - `CrystalCombat.Cooldown` and `BattleLevelCooldown` (`crystal_combat.go:271`, `battle_levels.go:181`) receive `slot` directly from `self.SkillCooldown(a, baseCD, slot)`, exempting slot `0` and scaling slots `1, 2, 10`.
- **Kakashi borrowed E (`server-go/internal/domain/tanks/kakashi.go`, `borrowed_e_rules.go`)**: `borrowed_e_rules.go:87` defines `10000072: {BlockBuffIDs: []int{346131, 346132}}`, and `kakashi.go:749` calls `SetBorrowedMode(true)` on `ApocalypseBehavior`. `apocalypse.go` now honors `ap.borrowed` asynchronously inside `apoc_cast` (`+100ms`) and suppresses Apocalypse `S1572` emission while keeping `346204` (`+50%` move speed).
- **Bots & AI (`server/domain/bots/bot_ai15.py`, `server-go/internal/domain/bots/profiles.go`, `profiles_ai01_20.go`)**: `10000072` maps to `ProfileAI15` (`DesiredRange=400`, `LastStand={10, 2}`). Core-bot observation outside `apocalypse.go` scope: `profiles_ai01_20.go:549, 2857` checks `HasBuff(346131)`/`HasBuff(346121)` without checking Python `bot_ai15.py:85` `burst_pending` (for the 200ms `apoc_burst` window), and `Controller` sends inputs through `actor.HandleInput` (`controller.go:907, 1165, 1179`).
- **XML data verified (`data/xmlpack/`)**:
  - `TankBaseTemplate_table.xml` (`10000072`): `nBullet=346100`, `nSkill1=346201`, `nSkill2=346301`, `nSkill3=346101`, `nSkill4=346401`.
  - `TankUpTemplate_table.xml` (`10000072` lv5): `iHp=3040`, `iArmor=125`, `iAttack=323`, `iCentesis=27`, `iEgArmor=132`, `iEgAtk=137`, `iEgCtsis=18`, `iFireInterv=450`, `iSpeed=170`, `nFireRange=552`.
  - `SkillTemplate_table.xml`: `346100` (`iLifeTime=700`, `iFlyRange=580`, `iWidth=48`), `346201` (`iCoolTime=6000`, `iRange=480`, `iReadyTime=100`, `iSRangeParam=72`), `346301` (`iCoolTime=25000`, `iFlyRange=840`, `iLifeTime=800`, `iReadyTime=100`), `346401` (`iCoolTime=8000`, `iCount=5`, `iFlyRange=600`, `iLifeTime=700`, `iReadyTime=100`, `iSRangeParam=30`).
  - `BuffTemplate_table.xml`: `346101..346103` (`iPersistTime=-1`, `iDeadExist=1`), `346112` (`5000`, `nEffectType=27`), `346113` (XML `15000`, code `30000ms`, `49`), `346121` (`3000`, `25`), `346131` (`3000`, `25`), `346132` (`2000`, `201` `nTypeParam=10` `0.5`), `346201` (`2000`, `201` `nTypeParam=11` `-0.5`), `346203` (`350`, `49`), `346204` (`2000`, `201` `nTypeParam=11` `0.5`), `346303` (`500`, `30`).

---

## Known Python bugs ported faithfully

1. **`346113` passive cooldown duration hardcoded to `30000ms` despite XML `iPersistTime=15000` (`apocalypse_actions.py:75-77`)**: Python sets `self.passive_ready_at = now + 30000` and passes `duration=30000` for `346113`, overriding XML `15000ms` (and tooltip "15 seconds"). Go matches `30000` (`apocalypse.go:124, 127`).
2. **`apoc_heal` ticks ignore current HP and `346112` removal (`apocalypse_actions.py:80-81, 141-146`)**: Each of the 5 ticks at `+1000..+5000ms` restores `4% MaxHP` as long as `alive && generation == data[0]`, even if HP climbed above `50%` or `346112` was removed/expired. Go matches identically (`apocalypse.go:130-136`).
3. **`346112` HoT relies on scheduled `apoc_heal` events rather than `BuffTemplate_table.xml`'s `nEffectType=27` periodic buff ticking**: Python uses `346112` purely as a visible status buff while scheduling ticks `1..5`. Go matches (`apocalypse.go:126, 130-136`).

---

## Python-oracle verification

Verified exact outputs against `server/domain/battle/battle_runtime.py` (`BattleArena`) on Map `101` (Lv5 Apocalypse `10000072` `MaxHP=3040, iAttack=323, iFireInterv=450, iSpeed=170` at `(444,612)` vs Lv5 Gundam `10000019` `MaxHP=2816` and Lv5 Kakashi `10000055`):

- **3s `346121` reload + `C510` 3-shot burst** (`(444,612)` -> `(564,612)`): Emitted exact `[1564, 1559, 1572]` (single `1572`, zero `1579`), cleared `346121`, and reduced Gundam HP `2816 -> 1728.593`.
- **E (`346201`) strip edge (`480 x 72`) & ASPD buff** (`(444,612)` -> `(600,612)`): Emitted single `1572` on cast; at `(600, 648)` (`side=36`) Gundam dropped `2816 -> 2453.531` with `346203`, Apocalypse gained `346204`, `346131`, `346132` (`fire_interval = 300`); at `(600, 649)` (`side=37`) Gundam stayed at `2816`.
- **Space (`346301`) distance-scaled explosion** (`(844, 612)`): Gundam dropped `2816 -> 1995.612` with `346303` stun (`500ms`) and `346302` spawned object.
- **R (`346401`) cone knockback + capped 5 pellets** (`(544, 612)`): Emitted 1 `MoveEvent` `(owner=2, x=784, y=612, speed=720, dir=8, kind=1)` with `forced_until=1000433`, and capped 5 pellets at `2.5 * AP` (`2816 -> 2429.367` + `346201`).
- **Passive `< 50% HP` trigger + cleanse + HoT** (`1600` ignore-armor hit with `346201` active): Cleansed `346201`, applied `346112` + `346113` (`end=now+30000`), healed `10% MaxHP` (`1744.000`), and ticked `+4% MaxHP` across `+1s..+5s` (`1865.600 -> 1987.200 -> 2108.800 -> 2230.400 -> 2352.000`).
- **Crystal `-0.2` CDR**: Slot cooldowns `{0: 450, 1: 4800, 2: 20000, 10: 6400}`.
- **Kakashi (`10000055`) borrowing `10000072` E** (`(444,612)` -> `(564,612)`): At `+100ms`, target Apocalypse HP dropped `3040 -> 2653.431`, Kakashi had `346204=True`, `346131=False`, `346132=False`, and `cooldowns[1] = t+10000`.

---

## Tests added / run

Added 6 dedicated E2E parity tests in `server-go/internal/domain/tanks/apocalypse_parity_test.go` driving `arena.HandleInput` (`C503`, `C510`), `ar.Step`, `Respawn`, `Arena.ShiftAll`, and `ValidateNoUnregisteredTimeFields`:

1. `TestApocalypseSpawnReloadBurstStealthRejectAndSingleCooldownPacket` — Permanent `346101..346103`, `CooldownPacket` defaults, rejected `C510`/`C503(0)` stealth `358902` preservation (`HandlesSlot0Cast`), single `S1572` / zero `S1579`, `346121` reload + 3-shot burst (`1728.593`), and stun cancellation of pending `apoc_burst` (`1366.124`).
2. `TestApocalypsePassiveCleanseHoTICDAndRespawn` — `<50% HP` trigger, harmful debuff `346201` cleanse, `346112` + `346113` (`30000ms`), exact `10% + 5*4%` HPs (`1744.000` -> `2352.000`), `30s` `passiveReadyAt` ICD, and death/`Respawn` reset.
3. `TestApocalypseEStripBoundsBurstBuffsAndSpeed` — Exact `480 x 72` strip bounds (`side=36` hit `2453.531` vs `side=37`/`along=-1`/`along=481` miss `2816`), `346204` (`speed=255`), `346131`/`346132` (`FireIntervalMS=300`), and 2-burst consumption restoring `450ms`.
4. `TestApocalypseSpaceDistanceScalingBlocksWaterWallAndObjExpire` — `346301` distance-scaled damage (`1995.612`), `346302` spawn + `2000ms` expiry (`ExpiredBullets`), Aquaman Q `96px` absorb, Daredevil `DodgeProjectile` (`ProjectileBlockedInArena`), and temporary water-wall interception.
5. `TestApocalypseRConeKnockbackMoveEventAndPelletCap` — Single `Direction: 8, Kind: 1, Speed: 720` `MoveEvent` pushing `+240px` (`544 -> 784`), `CCImmune` skip, and `2.5 * AP` pellet cap (`2429.367` + `346201`).
6. `TestApocalypseReadyInterruptCCDeathCrystalCDRShiftAllAndKakashiBorrow` — `100ms` ready windup blocks move/attack/speed, `S1583` interrupt on `EffectType 35`/`30`, Crystal `-0.2` CDR (`450/4800/20000/6400`), Kakashi borrowed `10000072` E (`2653.431`, `346204` only, no `346131`/`346132` or `346201` CD leak), and `Arena.ShiftAll(60_000)` mid-ready/HoT/reload preserving `math.MaxInt64` + passing `ValidateNoUnregisteredTimeFields`.

**Verification commands & results (after final Go edits):**
- `cd /opt/project/BangBang_Offline/server-go && gofmt -w internal/domain/tanks/apocalypse.go internal/domain/tanks/apocalypse_parity_test.go` -> exit `0`
- `cd /opt/project/BangBang_Offline/server-go && go build ./...` -> exit `1` (blocked in shared core `internal/domain/arena/actor.go:250:31: undefined: dc`, `1339:16: undefined: decMulStr`, `2502:26: undefined: apdCmp`; `go test` could not compile package `arena` / `tanks` until `actor.go` is repaired by the coordinator).
