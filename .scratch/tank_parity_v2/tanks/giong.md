# Tank Parity Review: `giong` (`10000043` / `GiongActions`)

- **Python Oracle**: `server/domain/actions/giong_actions.py` (`GiongActions`)
- **Go Implementation**: `server-go/internal/domain/tanks/giong.go` (`GiongBehavior`)
- **Go Tests**: `server-go/internal/domain/tanks/giong_parity_test.go`
- **XML Reference**: `TankBaseTemplate_table.xml` (`10000043`), `SkillTemplate_table.xml` (`317100`, `317101`, `317102`, `317201`, `317301`, `317401`), `BuffTemplate_table.xml` (`317101`, `317103`, `317211`, `317304`, `317311`, `317401`, `317402`, `317403`), `EffectTemplate_table.xml` (`317100`–`317411`).

## Function Parity Table

| Python (`GiongActions`) | Go (`GiongBehavior`) | Status | Notes |
|---|---|---|---|
| `SLOTS` / `__init__` | `giongSlots` / `GiongBehavior` / `NewGiongBehavior` | `match` | `0:317100, 1:317201, 2:317301, 10:317401`; `shotCount`, `enhancedCount`, `ready`. |
| — | `HandlesSlot0Cast` | `extra-in-go` | Required by Go `TankActor.executeCast` to prevent fallback slot-0 shot. |
| — | `IsReady` | `extra-in-go` | Required by Go `TankActor.IsChannelingOrReady()`. |
| `_cooldown` | `CooldownPacket`, `emitCD` | `match` | Emits S1572 (`EncodeCooldown`) with `count=-1` and `ownerID=self.ID`. |
| — | `syncCooldownSlots` | `diff` | Iterates `giongSlots` Go `map` in random order when populating `OrderedMap` `self.Cooldowns` (non-deterministic key order on respawn). |
| `on_spawn` | `OnSpawn` | `match` | Resets `shotCount = 0`, `enhancedCount = 0`, applies `317101`. |
| `blocked` | `Blocked` | `match` | `BaseBehavior.Blocked(...) || t.ready != nil`. |
| `interrupt` | `Interrupt` | `match` | Clears `ready`, emits `1583`, and if `slot == 2` sets `now + SkillCooldown(6000, 2)` and emits `1572`. |
| `on_target_death` | `OnTargetDeath` | `match` | Interrupts when `ready != nil && ready.targetID == target.ID`. |
| `_bamboo` | `bamboo` | `match` | Radius `144`, linear falloff `2.5 - 1.25 * dist / 144`, `Basic: true`, `SchoolPhysical`, applies `317103` to `primary`. |
| `_space_blast` | `spaceBlast` | `match` | Captures `MaxHP - HP` before hits, radius `168`, `3x` physical on locked target (`2x` others), `0.2 * missing` true damage, applies `317304`. |
| `_event('bamboo_ready')` | `Cast` delayed callback | `match` | Checks `t.ready == cast`, `Alive`, `Generation`, and `slot == 2` target validity; fires `317301` (`homing`) or `317401` (`basic`, `1.5x` speed, `through_walls`). |
| `_flight` | `HandleFlight` | `diff` | Missing `WaterWallRects` clamping/expiration; `CheckAbsorbed` placed after `contacts` loop (dead code on single-target hits and wrong order for piercing `317201`). |
| `cast` | `Cast` | `match` | Slot guards, target checks (`<= 960`, `!IsUntargetable`), CDR, `shotCount`, `enhancedCount`, `PrepareDisplacement`, `Cleanse`, buff application, `ready` windup & `SkillEvent(ready=1)`. |

## Go-vs-Python Findings

1. **[High] `HandleFlight` places `a.CheckAbsorbed` after the `contacts` loop** (`server-go/internal/domain/tanks/giong.go:243-247`)
   - In Python (`battle_runtime.py:574`), `_aquaman_absorbs` runs before `_flight` (and before homing `1562` retargeting and any contact damage).
   - In Go `giong.go`, `a.CheckAbsorbed` is called at line 243 **after** `for _, c := range contacts`. Because single-target shots (`317100`, `317102`, `317301`, `317401`) return early inside the `contacts` loop on hit, `CheckAbsorbed` is completely skipped whenever an enemy is hit (even if an Aquaman dash shield with 96px intercept radius or a `ProjectileAbsorber` was in front/within 96px), and for piercing `317201` it applies damage/stun to enemies before checking `CheckAbsorbed`.

2. **[High] `HandleFlight` ignores temporary water walls (`WaterWallRects`)** (`server-go/internal/domain/tanks/giong.go:151-268`)
   - In Python (`battle_runtime.py:449-480, 577-595`), `_water_blocked_flight` clamps every bullet (including `through_walls=True` skills `317201`, `317301`, `317401`) to `wall_due = max(previous, min(finish - 1, previous + math.floor((due - previous) * hit)))` when intersecting a water wall, processes contacts up to `wall_due`, and expires the bullet (`expired_bullets`) if not already terminated on an earlier contact/static wall.
   - Go `giong.go` never checks `a.WaterWallRects(nowMS)`, allowing Giong's basic shots, `317201`, `317301`, and `317401` to pass straight through Thuy Tinh's water walls.

3. **[Medium] `syncCooldownSlots` iterates a Go `map` when inserting into `OrderedMap` `self.Cooldowns`** (`server-go/internal/domain/tanks/giong.go:61`)
   - Iterating `for slot, skillID := range giongSlots` inserts cooldown slots into `self.Cooldowns` in randomized Go map order rather than deterministic slot order `[0, 1, 2, 10]`.

4. **[Low] `HandleFlight` passes `bullets=false` to `a.Map.WallContact` and `Cast` allocates a fresh `map[int]int64` per cast** (`server-go/internal/domain/tanks/giong.go:206, 292`)
   - `WallContact(start, end, 0, nil, false)` behaves the same when `padding == 0`, but passing `true` matches `actor.go:3190` and Python intent (`bullets=True`). Replacing `map[int]int64{...}[slot]` with a `switch` avoids per-cast map allocation.

## Fixes Applied

1. **`server-go/internal/domain/tanks/giong.go` (`HandleFlight`, `giongFlightSegment`)**:
   - Added temporary water-wall blocking via `a.WaterWallRects(nowMS)`, clamping the step time `stepMS` to `max64(Previous, min64(Finish-1, Previous+floor((nowMS-Previous)*wh)))` and recomputing the linear or homing segment at `stepMS`, then expiring the bullet (`ExpiredBullets`) when blocked by water without hitting an earlier target or static wall.
   - Moved `a.CheckAbsorbed(self, proj, start, end, proj.Previous.AtMS, stepMS)` before `EncodeRetarget` and before the `contacts` loop so 96px absorbers (e.g., Aquaman) and `ProjectileAbsorber`s intercept single-target and piercing projectiles before retarget packets or contact damage.
   - Passed `bullets=true` to `a.Map.WallContact(start, end, 0, nil, true)` and ensured `stepMS` is passed consistently to `ActorContact`, `ProjectileBlockedInArena`, `Damage`, `ApplyBuff`, `bamboo`, `spaceBlast`, and `proj.Previous.Set(stepMS)`.
2. **`server-go/internal/domain/tanks/giong.go` (`syncCooldownSlots`, `OnSpawn`, `Cast`)**:
   - Replaced randomized `range giongSlots` iteration in `syncCooldownSlots` with deterministic `giongSlotOrder = [...]int{0, 1, 2, 10}`.
   - Defensively cleared `t.ready = nil` in `OnSpawn`.
   - Replaced per-cast `map[int]int64` allocation in `Cast` with a `switch slot`.
3. **`server-go/internal/domain/tanks/giong_parity_test.go`**:
   - Added `TestGiongCombatOracleBasicESpaceAndR` (verifying 3-shot cycle including misses, exact Python oracle HP progression `2816 -> 2436.455 -> 1803.879 -> 1259.864 -> 189.546`, `317103`/`317211`/`317311`/`317304`/`317401`/`317402`/`317403`, R cleanse, enhanced count preservation on `317401` and consumption on 3 basics, and `ShiftAll(5000)` mid-windup).
   - Added `TestGiongWallsWaterWallsAbsorbAndInterception` (static wall blocking `317102` without AoE explosion, `317201` passing static wall, `WaterWallRects` expiring `317201`, and `CheckAbsorbed` intercepting `317100` at 96px before hitting an enemy behind).
   - Added `TestGiongSpaceBodyBlockAndDeathRespawn` (body-block interception of `317301` without hitting distant locked target, `OnTargetDeath` interrupt with 6000ms CD, and death/respawn re-applying `317101`).
   - Verified `gofmt -l` empty and `go test -v -run "^TestGiong" ./internal/domain/tanks/` passes (4/4 tests).

## Shared-File Issues (Deferred to Phase 3)

- **`server-go/internal/domain/bots/profiles.go:185`**: `BasicRange` for `10000043` checks only `actor.HasBuff(317402, nowMS)`, whereas Python `server/domain/bots/bot_ai03.py:42` checks `actor.enhanced_count and actor.has_buff(317402, now)`. (In practice `giong.go` removes `317402` when `enhancedCount` hits 0, so behavior matches when buffs are intact.)
- **`server-go/internal/domain/tanks/zoro.go` / `tsubasa.go` & `actor.go:3310` (`CheckAbsorbed`)**: Unlike `AquamanBehavior.AbsorbProjectile` (which checks for earlier non-absorber targets along the segment, matching Python `_aquaman_absorbs`), `ZoroBehavior.AbsorbProjectile` (`351401`) and `TsubasaBehavior.AbsorbProjectile` (`386111`) do not check whether an earlier target had a smaller contact fraction `h < hit`, and `TsubasaBehavior.AbsorbProjectile` hardcodes contact radius `36.0` even for wider projectiles like `317201` (radius `72.0`). In Python, `351401` and `386111` are evaluated inside `projectile_blocked` per-contact in sorted fraction order.

## Known Python Bugs (ADR-0005)

- None identified in `server/domain/actions/giong_actions.py`. (Python explicitly records intentional design rules: cast-count passive on slot 0 including misses while excluding R active `317401`, linear radial falloff `2.5 - 1.25 * d / 144`, and uncapped 20% missing-HP true damage on `317301`.)

## Skill Description vs Python Discrepancies

1. **Passive 3rd-shot trigger (`317101`)**: XML `317101` says "每3次普攻的第3击命中敌人后发生爆炸" (3rd basic attack explodes on hitting an enemy), whereas Python increments `shot_count` on every slot-0 **cast** (including misses) and only triggers the radial explosion if `317102` hits an enemy before hitting a wall or expiring.
2. **Projectile widths / contact radii (`317100`, `317102`, `317301`, `317401`)**: XML specifies `iWidth=48` for `317100` and `317301` and `iWidth=72` for `317102` and `317401`, whereas Python uses `TANK_CONTACT_RADIUS = 36` for all four (`72` only for `317201`).
3. **Passive AoE falloff & target filtering (`317102` / `317401`)**: XML `Effect 317102` specifies `iBurstHarm=90`, whereas Python uses linear distance falloff `2.5 - 1.25 * dist / 144` (250% at center down to 125% at edge 144) and skips `is_area_targetable()` filtering. Also `317401` uses `through_walls=True` while `317102` stops on static walls.
4. **Space true-damage cap & 1.5x primary bonus (`317301`)**: XML `Effect 317302` includes `iEffectUpperType=2, fEffectUpperRate=0.4`, whereas Python intentionally leaves the 20% missing-HP true damage uncapped (`missing * D('.2')`). Also, Python applies the 1.5x primary-target bonus (`3x` physical) via `target.id == flight['target'] and target.generation == flight['target_generation']` directly rather than checking buff `317311` on the target (so cleansing `317311` does not reduce the 3x damage).
5. **R buff duration (`317402` / `317403`)**: XML skill description mentions 2s move speed and next 3 basic attacks without mentioning the 4s expiration window (`iPersistTime=4000` in `BuffTemplate_table.xml`), which Python enforces via `_buff`.
