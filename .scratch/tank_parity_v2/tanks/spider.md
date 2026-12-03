# Tank Parity Report: `spider` (`10000008` / `SpiderActions` / `SpiderBehavior`)

- **Tank**: Spider Man (`nTankId=10000008`)
- **Python Oracle**: `server/domain/actions/spider_actions.py` (`SpiderActions`)
- **Go Implementation**: `server-go/internal/domain/tanks/spider.go` (`SpiderBehavior`)
- **Go Parity Tests**: `server-go/internal/domain/tanks/spider_parity_test.go`
- **Slots**: `0: 303100` (`303131` when buff `303113` active), `1: 303201` (E), `2: 303301` (Space), `10: 303401` (R, 3 charges)
- **Additional Cross-File References**:
  - `server/domain/battle/battle_runtime.py:36` (`SUPPORTED_TANKS`)
  - `server/domain/battle/tank_actions.py:958, 976, 1203` (`303136`, `303111`, `303305`)
  - `server/domain/battle/battle_runtime.py:574` (`_aquaman_absorbs` before `_flight`)
  - `server/domain/battle/borrowed_e_rules.py` / `server-go/internal/domain/tanks/borrowed_e_rules.go:79` (`10000008: {HasScaledERefund: true, ERefundScale: 1}`)
  - `server-go/internal/domain/arena/skin_effects.go:104-109` (skin `10142` remaps `303100 -> 403100`)

---

## 1. Function Parity Table

| Python Symbol (`spider_actions.py`) | Go Symbol (`spider.go`) | Initial Status | Final Status | Notes |
|---|---|---|---|---|
| `SLOTS` | `spiderSlots` | `match` | `match` | `{0: 303100, 1: 303201, 2: 303301, 10: 303401}` |
| `SpiderActions.__init__` | `NewSpiderBehavior` + `Init` | `diff` | `match` | `syncRCharge` iterated Go map `spiderSlots` in random order; fixed to deterministic slice |
| `SpiderActions._cooldown` | `emitCD` + `CooldownPacket` | `match` | `match` | Overrides slot `0 -> 303131` on `303113`, slot `10` with `(rCount, rNextCharge)`, emits `S1579` when `changed && ID == 1` |
| `SpiderActions._resource` | `resource` | `match` | `match` | Stasis suppresses MP changes; clamps `[0, iMp]`; emits MP scene update only on change |
| `SpiderActions.on_spawn` | `OnSpawn` | `match` | `match` | Registers `rNextCharge`, syncs R charges, sets `MP = iMp`, emits MP, applies `303101/303102`, starts 1s `stepRegen` |
| `SpiderActions.remove_buff` | `RemoveBuff` | `match` | `match` | On `303113` removal emits `S1579` (`changed=true`) and `S1572` (`changed=false`) for slot 0 |
| `SpiderActions.damage` | `dealEnergy` + `OnDamageDealt` | `diff` | `match` | Go previously only granted `303121/303122` in `dealEnergy`, missing non-basic guild/map damage; added `OnDamageDealt` with `inDealEnergy` guard |
| `SpiderActions.update` | `Update` | `match` | `match` | Loops `rCount < 3 && now >= rNextCharge` adding `SkillCooldown(6000, -1)` and clearing at `3` |
| `SpiderActions.interrupt` | `Interrupt` | `match` | `match` | Clears `dash` + removes `303202/303203`; on `!Alive` removes `webs` & `fields` (`destroyed=false`) and clears `webDots` |
| `SpiderActions._web` | `spawnWeb` | `match` | `match` | Spawns object `303402` for 8000ms and starts immediate `stepWebTick` |
| `SpiderActions._web_contact` | `webContact` | `match` | `match` | Checks `RejectBuff` (`EffectType: 201`), applies `303403/303404/303405` to target + `303406` to self, manages `webDots` 2000ms window & 1000ms DoT loop |
| `SpiderActions._clipped` | `clipped` | `match` | `match` | Clamps to tank bounds, checks `WallContact(..., 36, nil, false)`, backtracks `0.001`, rounds |
| `SpiderActions.on_bullet_hit` | `OnBulletHit` | `diff` | `match` | `SetMotion` passed `dir=0` before `emitMoveScene`, emitting a duplicate bogus `MoveEvent`; fixed to `dir=8` |
| `SpiderActions._event('pull_web')` | `stepPullWeb` | `match` | `match` | Polls every 20ms during pull; applies root `303141` if target contacts any active web within 72px |
| `SpiderActions._event('spider_regen')` | `stepRegen` | `diff` | `match` | Default `iMpRecover` fallback was `5` instead of XML `10`; updated to `10` |
| `SpiderActions._event('spider_shot')` | Inline closures in `Cast` cases `0`, `10` | `match` | `match` | Checks `Alive && Generation == gen && !Blocked("attack")` after 100ms delay; fires `303131` (`1.5x`) or `303401` (`1.05x`) with captured `start`/`power` |
| `SpiderActions._event('spider_dash')` | `stepDash` | `match` | `match` | 72px enemy contact (`2.46x` energy, `303213/303214/303215`, `+25` MP, `0.75x` heal); 144px web absorb destroys web (`destroyed=true`) and resets slot 1 CD |
| `SpiderActions._event('web_tick')` | `stepWebTick` | `match` | `match` | 100ms tick; 72px enemy contact; expires web at `end` (`destroyed=false`) |
| `SpiderActions._event('web_dot')` | `stepWebDot` | `match` | `match` | 1000ms periodic `0.5x` energy damage while `dot` matches `webDots[key]`, alive, same gen, `dueMS <= dot.end`, same `303403` buff version |
| `SpiderActions._event('spider_field_open')` | Inline closure in `Cast` case `2` | `match` | `match` | Replaces `303311` with `303301` (`destroyed=true`), queues 6x1000ms damage ticks, `stepFieldClock`, `stepFieldPresence`, and `end` |
| `SpiderActions._event('spider_field_presence')` | `stepFieldPresence` | `match` | `match` | Every 500ms applies `303303/303305` to enemies within 300px |
| `SpiderActions._event('spider_field_damage')` | Inline closure in `Cast` case `2` | `match` | `match` | Every 1000ms deals `0.6x` periodic energy damage to enemies <= 300px and restores `20` MP if caster <= 300px |
| `SpiderActions._event('spider_field_clock')` | `fieldClock` + `stepFieldClock` | `diff` | `match` | Called `t.Update` instead of `self.Update` (missing `SyncSpeed`/`Crystal`/`Guild` update inside field clock); fixed to `self.Update(a, nowMS)` |
| `SpiderActions._event('spider_field_end')` | Inline closure in `Cast` case `2` | `match` | `match` | Runs final `fieldClock`, removes field, calls `RemoveObject(..., true)` |
| `SpiderActions._flight` | `HandleFlight` | `diff` | `match` | `CheckAbsorbed` was gated inside `if best != nil`, missing Aquaman 96px dash shield absorb when `best == nil`; moved `CheckAbsorbed` before target/wall check and guarded `max64(1, Finish-Begin)` |
| `SpiderActions.cast` | `Cast` | `diff` | `match` | Case `1` passed `dir=0` to `SetMotion` before `emitMoveScene` (duplicate `MoveEvent`); fixed to `dir=8`. Also implemented `HandlesSlot0Cast() == true` |

---

## 2. Go-vs-Python Findings (by Severity)

### High
1. **`HandleFlight` (`303401` R web) gated `a.CheckAbsorbed` inside `if best != nil`** (`spider.go:404-409`)
   - In Python (`battle_runtime.py:574`), `_aquaman_absorbs` runs before `_flight` with a 96px absorb radius regardless of whether a 36px body contact exists (`best != nil`).
   - In Go, `a.CheckAbsorbed` was only called when `best != nil`, so Spider's R projectile passed straight through Aquaman's 96px dash shield whenever the projectile was between 36px and 96px from Aquaman.
   - **Fix**: Move `a.CheckAbsorbed(self, proj, start, end, proj.Previous.AtMS, nowMS)` immediately after `start`/`end` calculation (matching `TankActor.FlightStep` and Python `battle_runtime.py`), and guard `total := float64(max64(1, proj.Finish.AtMS-proj.Begin.AtMS))`.

### Medium
2. **Duplicate `MoveEvent` emitted in `Cast` case `1` (E dash) and `OnBulletHit` (empowered basic pull)** (`spider.go:340, 514`)
   - Both sites called `SetMotion(..., 720, 0, 3, nowMS)` with `dir = 0` (`!= 8`) and then called `emitMoveScene(..., 720, 3)`.
   - `TankActor.setMotionClipped` (`actor.go:645`) emits a `MoveEvent` at `start` whenever `dir != 8`, whereas Python `_set_motion` emits nothing and only `scene(moves=(_move_event(dest, 720, 3),))` is emitted.
   - **Fix**: Pass `dir = 8` to `SetMotion` in both `Cast` case `1` and `OnBulletHit`.

3. **Non-basic passive stacks (`303121`/`303122`) omitted for non-`dealEnergy` skill damage (e.g. Guild skills)** (`spider.go:234-242`)
   - Python overrides `SpiderActions.damage` so any non-basic damage with `lost` (`HPLoss > 0`) while alive grants `303121` and `303122`.
   - Go only applied `303121/303122` inside `dealEnergy` (missed by guild skills or any external non-basic `Damage` call).
   - **Fix**: Implement `OnDamageDealt` on `SpiderBehavior` guarded by `!t.inDealEnergy` so `dealEnergy` keeps exact post-`Damage` ordering for Spider's 4 skills (and Kakashi borrowed E) while `OnDamageDealt` covers guild skills / external non-basic damage.

4. **`fieldClock` called `t.Update` instead of `self.Update`** (`spider.go:666`)
   - Python `spider_field_clock` calls `self.update(now)` (which includes `super().update(now)` = `sync_speed` + crystal regen + guild passives, plus `SpiderActions.update`).
   - Go called `t.Update(a, self, nowMS)` only.
   - **Fix**: Call `self.Update(a, nowMS)`.

### Low
5. **Non-deterministic map iteration in `syncRCharge` & fallback constant in `stepRegen`** (`spider.go:85, 180`)
   - `syncRCharge` iterated `range spiderSlots` (Go map) when populating `self.Cooldowns` (`OrderedMap`). Changed to `for _, s := range []int{0, 1, 2, 10}`.
   - `stepRegen` fallback for `iMpRecover` was `5` instead of XML `10`. Changed to `10`.

---

## 3. Fixes Applied
- `server-go/internal/domain/tanks/spider.go`:
  - Added `inDealEnergy bool` field to `SpiderBehavior` and implemented `OnDamageDealt` to cover all non-basic HP-loss damage while keeping `dealEnergy` post-`Damage` ordering.
  - Changed `syncRCharge` loop from `range spiderSlots` to `for _, s := range []int{0, 1, 2, 10}`.
  - Updated `stepRegen` fallback for `iMpRecover` from `5` to `10`.
  - Changed `SetMotion` `dir` from `0` to `8` in `OnBulletHit` and `Cast` case `1` so only the single `emitMoveScene(..., 720, 3)` `MoveEvent` is emitted.
  - Moved `a.CheckAbsorbed` in `HandleFlight` before the target/wall scan and guarded `total := float64(max64(1, proj.Finish.AtMS-proj.Begin.AtMS))`.
  - Changed `t.Update(a, self, nowMS)` to `self.Update(a, nowMS)` in `fieldClock`.
- `server-go/internal/domain/tanks/spider_parity_test.go`:
  - Added end-to-end parity tests via `arena.HandleInput` covering:
    - E dash (`303201`) single `MoveEvent` (`Direction=8`, `Kind=3`), damage/slow/MP/heal, web absorption destroying web and resetting E cooldown, and wall-clipping.
    - R (`303401`) web deployment, DoT (`303403`, 50% `iEgAtk` periodic), Aquaman 96px dash shield absorption of `303401`, and charge refill with `ShiftAll`.
    - Empowered basic (`303131`) pull + `303136` damage immunity + web-pull root (`303141`) + single `MoveEvent` per actor + passive `303121`/`303122` stacks.
    - Space (`303301`) 500ms windup (`303311` -> `303301`), 6x1000ms AoE damage + 20 MP regen + `+30%` damage amp (`303305`), 3x (`+200%`) cooldown & R charge acceleration (`fieldClock`), interrupt/death cleanup, and `ShiftAll` pause/resume parity.

---

## 4. Shared-File Issues (Deferred to Phase 3)
- None discovered specifically blocking Spider. (Note: `actor.go` handles `303111`, `303136`, `303305`, `303112`, `303132`, `303133`, `303141` accurately; `borrowed_e_rules.go:79` registers `10000008`.)

---

## 5. Known Python Bugs (ADR-0005)
1. **Duplicate `S1572` cooldown packet on empowered basic cast** (`spider_actions.py:49-53, 391-393, 439`): `cast(0)` with `303113` calls `remove_buff(303113)` (which emits `_cooldown(0, True)` and `_cooldown(0)`) and then `cast` appends `[self._cooldown(0)]` again.
2. **Stale cast-origin `start` used after 100ms windup** (`spider_actions.py:181-194, 393, 405`): `303131` and `303401` pass the `start` captured at `T` rather than `position_at(T+100)` when `spider_shot` fires at `T+100`. Ported faithfully via `Start: &start` in Go.
3. **`r_next_charge` truthiness check at timestamp 0** (`spider_actions.py:64`): `if self.r_next_charge` treats `0` as inactive; unreachable at real Unix-ms timestamps.

---

## 6. Skill Description vs Python Discrepancies
1. **Normal Attack (`303100`)**: XML `szDesc` says generic basic-stat damage ("theo chỉ số cơ bản"), whereas Python deals `100% iEgAtk` Energy damage (`school='energy'`).
2. **Passive (`303101` / `303401`)**:
   - `303101` `szDesc` states stacks are gained on skill cast ("Mỗi lần thi triển kỹ năng"), whereas `303401` `szDesc` and `BuffTemplate 303102` state stacks are gained when skills deal damage (`lost and not basic` in Python).
   - `303101` `szDesc2` says Space (`剧毒蛛网`) grants double invincibility duration (1s via unused `303610`/`303611`), whereas Python grants the same 0.5s `303111` for all skills (`slot != 0`).
3. **E Dash (`303201` / `303211` / `303701`)**:
   - `303211` `szDesc` says "每碰撞到一个目标回复75%生命值" (75% HP), whereas `303201` says `75% iEgAtk` HP; Python uses `0.75 * iEgAtk`.
   - `303701` (unused alternate template) says dash through walls ("Lướt xuyên tường"), whereas `303201` and Python `_clipped` stop at walls.
4. **Space Field (`303301` / `BuffTemplate 303305`)**:
   - `303301` `szDesc` says "Kỹ năng vô hiệu với kiến trúc" (ineffective against structures), whereas Python iterates all `target.alive and target.camp != self.camp` without filtering `map_object`/`totem`/`base_robot` (structures still reject buffs via `RejectBuff`).
   - `BuffTemplate 303305` `szBuffDesc` says `+30%` damage from web dash ("受到蛛丝飞行的伤害提高30%"), whereas `303301` `szDesc` and Python `tank_actions.py:1203` apply `+30%` incoming damage from all sources.
5. **R Web (`303401`)**:
   - XML says shoot web to target point ("bắn mạng nhện đến điểm chỉ định"), whereas Python fires along the ray to full `iFlyRange = 480` (ignoring clicked distance unless hitting a target or wall earlier).
   - `303131` `szDesc` is generic placeholder text ("普通炮弹，基础属性伤害"), whereas Python deals `1.5x iEgAtk` energy damage, grants `303136` (0.5s all-damage immunity) to Spider, pulls both tanks to 72px apart, and roots the target for 1s (`303141`) if pulled across a web.
6. **Unused Variant Templates (`303600`, `303601`, `303701`, `303801`, `303610`, `303611`, `303711`, `303801`, `303811`)**: Present in XML tables; not used by `SpiderActions` in Python.

---

## 7. Cross-Package Callers / Callees Audit
- `server-go/internal/domain/tanks/factory.go:26`: `10000008` constructs `NewSpiderBehavior()`.
- `server-go/internal/domain/arena/actor.go`:
  - `HandleInput` -> `executeCast`: `SpiderBehavior.HandlesSlot0Cast() == true` ensures slot 0 is handled by `SpiderBehavior.Cast` (and rejected cleanly when `303112` basic-silence is active).
  - `executeCast` emits `CooldownPacket(a, t, req.Slot, nowMS)` when `castEmitted == true`; `SpiderBehavior.emitCD` skips duplicate emission when `a.ActiveCaster == self && !changed && slot == a.CurrentSlot`.
  - `DamageImmune`: checks `303136` (all damage) and `303111` (non-periodic damage).
  - `Damage`: applies `+30%` incoming damage for `303305`.
  - `FlightStep`: delegates `303401` to `SpiderBehavior.HandleFlight` and `303131` hit callback to `SpiderBehavior.OnBulletHit`.
  - `handleDeath`: calls `Interrupt` (`!self.Alive` cleans up `webs`, `fields`, `webDots`, `dash`).
- `server-go/internal/domain/arena/skin_effects.go:104`: Skin `10142` remaps `303100 -> 403100` in outbound `S1564` `Fires`.
- `server-go/internal/domain/tanks/borrowed_e_rules.go:79`: `10000008` allows Kakashi borrowed E with `HasScaledERefund: true, ERefundScale: 1` (no disabled passives; `stepDash` uses `dealEnergy` and `resource` + `RestoreHP` cleanly).
