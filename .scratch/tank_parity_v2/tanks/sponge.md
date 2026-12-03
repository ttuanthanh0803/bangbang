# Logic Parity Review Report: `sponge` (`SpongeActions` / `10000045`)

- **Key**: `tank_sponge`
- **Tank ID**: `10000045` (`Bọt Biển`)
- **Python Oracle**: `server/domain/actions/sponge_actions.py` (`SpongeActions`)
- **Go Implementation**: `server-go/internal/domain/tanks/sponge.go` (`SpongeBehavior`)
- **Go Parity Tests**: `server-go/internal/domain/tanks/sponge_parity_test.go`
- **Cross-File References**:
  - `server/domain/battle/battle_runtime.py`: `_aquaman_absorbs`, `_water_blocked_flight`, `SUPPORTED_TANKS` (`10000045`)
  - `server/domain/battle/tank_actions.py`: `TankActions` (`add_object`, `remove_object`, `restore_hp`, `damage`, `_buff`, `shoot`, `_flight`, `projectile_blocked`, `handle`)
  - `server/domain/battle/borrowed_e_rules.py:227` / `server-go/internal/domain/tanks/borrowed_e_rules.go:46`: `10000045` disables `_passive` when Kakashi borrows Sponge's E (`319201`).
  - `server/domain/bots/bot_ai06.py` / `server-go/internal/domain/bots/profiles_ai01_20.go` (bot AI06 profile).

---

## 1. Function Parity Table

| Python Method / Symbol (`sponge_actions.py`) | Go Method / Symbol (`sponge.go`) | Status (Pre-Fix) | Notes |
|---|---|---|---|
| `SLOTS = {0: 319100, 1: 319201, 2: 319301}` | `spongeSlots = map[int]int{0: 319100, 1: 319201, 2: 319301}` | `match` | Slot-to-skill map matches (no R slot 10). |
| `__init__` (`self.cooldowns`, `self.soaps`) | `newSpongeBehavior`, `OnSpawn` (`Delete(10)`) | `match` | `soaps` map initialized; slot 10 removed on spawn. |
| `_cooldown(self, slot)` | `CooldownPacket` + `HandlesSlot0Cast` | `match` | Emits 26-byte `S1572` (`<IBbQQI`) with `SLOTS[slot]` and `CooldownEnd(slot)`. |
| `on_spawn(self, now)` | `OnSpawn` | `match` | Applies permanent passive buff `319101` (`iPersistTime=-1`, `iDeadExist=1`) and deletes slot 10. |
| `_lob(self, template, start, dest, now, power)` | `lob` | `diff` | **Double-shift bug**: `lob` calls `a.RegisterDeadline(&proj.Begin, &proj.Previous, &proj.Finish)` AND `a.RegisterProjectile(proj)`, causing `Arena.ShiftAll` to shift `Begin/Previous/Finish` twice. |
| `_passive(self, now, generation)` | `passive` | `diff` | Missing borrowed-E guard (`self.TankID != 0 && self.TankID != 10000045`); Kakashi borrowing `319201` would trigger Sponge's passive heal + soap throw. |
| `_area(self, center, radius, raw, buff, now, generation)` | `area` | `match` | Iterates `ActorsInOrder()`, skips dead/ally, does not filter stealth (`IsAreaTargetable`), deals energy damage (`skillID=0`), applies `buff`, triggers `passive` if `HPLoss > 0`. |
| `_flight(self, flight, now)` | `HandleFlight` | `diff` | Missing water-wall blocking (`a.WaterWallRects(nowMS)`) for both `319201` and `319102`, and missing `a.CheckAbsorbed` (`_aquaman_absorbs`) for `319102`. |
| `_event(self, now, kind, data)` (`'sponge_pickup'`) | `checkSoap` | `match` | Polls every 50ms up to `end`, uses `CircleContact(..., 36)` with `(frac, id)` tiebreak, excludes dead/untargetable, removes object (`destroyed=true` on pickup, `false` on expire), heals ally/self 10% `MaxHP` or applies `319104` to enemy. |
| `cast(self, slot, start, dest, target_id, now)` | `Cast` | `diff` | Calls `startSlotCooldown(...)` which emits `S1579` + `S1572`, and then `executeCast` emits a second `S1572` (3 packets vs Python's single `S1572`), and passes `slot=-1` instead of `slot` for slots 1/2 to `SkillCooldown`. |

---

## 2. Go-vs-Python Findings

### High
1. **Double-shifting of `lob` projectile deadlines on `ShiftAll` (`sponge.go:73`)**
   - `lob()` registers `&proj.Begin, &proj.Previous, &proj.Finish` into `a.Deadlines` via `a.RegisterDeadline(...)` in addition to `a.RegisterProjectile(proj)`.
   - `Arena.ShiftAll(deltaMS)` (`server-go/internal/domain/arena/arena.go:982, 986-988`) shifts both `a.Deadlines` and every active projectile (`proj.Shift(deltaMS)`), shifting `Begin`, `Previous`, and `Finish` by `2 * deltaMS` while the queued `FlightStep` callback is only shifted by `deltaMS`. After pause/resume (`ShiftAll`), `(nowMS - proj.Begin.AtMS) / denom` becomes negative and `proj.Finish` is delayed by an extra `deltaMS`.
2. **Missing water-wall blocking & soap `CheckAbsorbed` in `HandleFlight` (`sponge.go:132-184`)**
   - In Python `server/domain/battle/battle_runtime.py:449-595`, every `kind == 'bullet'` flight (including `319201` E bubble and `319102` thrown soap) runs `_aquaman_absorbs` and `_water_blocked_flight`.
   - In Go, `HandleFlight` returns `true` for `319201` and `319102`, bypassing `TankActor.FlightStep`'s water-wall check. Neither `319201` nor `319102` checks `a.WaterWallRects(nowMS)`, so both pass through/detonate across water walls. Additionally, `319102` skips `a.CheckAbsorbed`, whereas Python `_aquaman_absorbs` intercepts `319102` as well.
3. **Borrowed E executes disabled `_passive` (`sponge.go:86`)**
   - `server/domain/battle/borrowed_e_rules.py:227` disables `_passive` for donor `10000045` when Kakashi borrows Sponge's E (`319201`).
   - Go `SpongeBehavior.passive()` does not check `self.TankID`, so `SpongeBehavior.area()` triggers Sponge's 10% MaxHP heal and soap spawn on Kakashi when Kakashi deals HP damage with borrowed `319201`.

### Medium
4. **Extra `S1579` and duplicate `S1572` cooldown packets in `Cast` (`sponge.go:238`)**
   - `sponge.go:238` calls `startSlotCooldown(a, self, skillID, slot, baseCD, nowMS)` (which emits `S1579` for actor 1 + `S1572`, and calls `skillCooldown(a, baseMS)` passing `slot = -1` for slots 1/2), and then `TankActor.executeCast` (`actor.go:3543`) emits `CooldownPacket` (`S1572`) again. Python `sponge_actions.py:176-189` computes `self.skill_cooldown(..., slot)` and emits a single `1572` packet.

### Low / Verified Clean
- **Passive landing candidates**: `(72, 120, 168)` x 16 angles with `pycompat.Round`, `ClampTankPosition` equality, and `WallContact(pos, pos, 0, nil, false)` matches Python (`_bullet_bins` used when `padding == 0`).
- **Stealth AoE targeting**: `_area` does not filter by `IsAreaTargetable`, matching Python (`target.alive and target.camp != self.camp`).
- **Soap pickup persistence & tiebreaking**: Soaps persist across Sponge's death/respawn, poll every `50ms`, exclude untargetable actors (`IsUntargetable`), tie-break by `(frac, actor.ID)`, heal allies/self 10% `MaxHP`, and apply `319104` to enemies.

---

## 3. Fixes Applied

All fixes will be applied strictly within `server-go/internal/domain/tanks/sponge.go` and verified in `server-go/internal/domain/tanks/sponge_parity_test.go`:
1. **`lob`**: Remove `a.RegisterDeadline(&proj.Begin, &proj.Previous, &proj.Finish)` so `proj` is shifted once via `a.RegisterProjectile(proj)`.
2. **`passive`**: Add `if self.TankID != 0 && self.TankID != 10000045 { return }` so Kakashi's borrowed E does not trigger Sponge's disabled `_passive`.
3. **`HandleFlight`**: Run `a.CheckAbsorbed` for both `319201` and `319102`; check `a.WaterWallRects(nowMS)` via `geometry.RectContact(start, end, water, 0)` to compute `stepMS`/`end` matching `_water_blocked_flight`; evaluate `319201` `ProjectileBlockedInArena` over `[prevMS, stepMS]`; and expire/unregister the projectile on water-wall hit. Update `proj.Pos = end`.
4. **`Cast`**: Replace `startSlotCooldown(a, self, skillID, slot, baseCD, nowMS)` with `self.SetCooldown(slot, skillID, nowMS+self.SkillCooldown(a, baseCD, slot))` so `executeCast` emits a single `S1572` packet via `CooldownPacket`.

---

## 4. Shared-File Issues (Deferred to Phase 3)

1. **`server-go/internal/pycompat/mt19937.go:135` (`PythonRandom.Intn`)**: Uses `int(r.Float64() * float64(n))` (CPython 2 style) instead of CPython 3's `_randbelow_with_getrandbits(n)` used by `random.choice(candidates)` in `sponge_actions.py:72`. Un-overridden RNG soap-drop candidate selection diverges when seeded with MT19937.
2. **`server-go/internal/domain/arena/actor.go:3549` (`executeCast`)**: Only removes `358902` on accepted cast, whereas `tank_actions.py:1912-1913` removes both `358902` and `30105`.
3. **`server-go/internal/domain/arena/actor.go:987` (`ProjectileBlockedInArena`)**: Does not handle `386111` (Tsubasa/Kakashi) projectile reflection like `tank_actions.py:292-295`.
4. **`server-go/internal/domain/tanks/borrowed_e_rules.go:316-328` (`isDonorPending`)**: Only checks `a.ActiveProjectiles()` for `10000070` (Deadpool) and `10000049` (Transformer), omitting other projectile donors such as `10000045` (Sponge). When Kakashi (`10000055`) casts borrowed Sponge E (`319201`), `KakashiBehavior.Update` (`kakashi.go:909-923`) prunes the borrow session before `319201` completes its flight, causing `KakashiBehavior.HandleFlight` to fall through to `TankActor.FlightStep` instead of `SpongeBehavior.HandleFlight`. (In Python `kakashi_borrowing.py:220-247`, any pending callback bound to a borrowed view keeps the session alive.)

---

## 5. Known Python Bugs (ADR-0005)

1. **`sponge_actions.py:16` / `sponge_actions.py:70`**: If `candidates` is empty in `_passive`, Python raises `RuntimeError('No legal soap landing point on the supported map')`; Go safely returns early (all supported maps have open points within 72..168px).
2. **`sponge_actions.py:83`**: `_area` calls `self.damage(..., school='energy')` without forwarding `flight['source_generation']`, so if Sponge dies and respawns before E lands, `damage_credit` uses the post-respawn generation (while `_passive` uses `flight['source_generation']` and is skipped). Go's `dealSchoolDamage` (`HasSourceGen: false`) matches Python faithfully.

---

## 6. Skill Description vs Python Discrepancies

1. **Stale / Unused Electric Soul (`电魂`) XML Templates & Descriptions (`319101`, `319111`, `319311`, `319401`, `319411`)**:
   - `SkillTemplate_table.xml` `[319101]` (`捡肥皂`) has `szDesc2` describing Electric Soul's ball lightning (`球状闪电`, gain buff / confuse enemy), and `BuffTemplate_table.xml` `[319101]` is named `球状闪电` (`nEffectType=200`, `iPersistTime=-1`).
   - `SkillTemplate_table.xml` also contains unused Electric Soul skills `[319111]` (`球状闪电`), `[319311]` (`电磁干扰`, 200%/250% energy damage + 1.5s confuse twice + -50% physical damage), `[319401]` (`电能转换`, 200 energy passive/channel R), and `[319411]` (`电能转换`). None of these belong to Sponge's kit in `TankBaseTemplate_table.xml` (`nBullet=319100`, `nSkill1=319201`, `nSkill2=319301`, `nSkill3=319101`, `nSkill4=` empty) or `sponge_actions.py`. Meanwhile `319311` is used as the *buff* ID (`发驾照`, 3s confusion) in `BuffTemplate_table.xml` and `EffectTemplate_table.xml` for Space (`319301`).
2. **Soap (`319102`) Throw Range / Targeting (`SkillTemplate_table.xml` `[319102]` vs `sponge_actions.py:54-73`)**:
   - XML `[319102]` lists `iRange=336, iFlyRange=336, iSType=2, iSelParam=168`, whereas Python uses the approved temporary landing rule: 16-angle search at radii `(72, 120, 168)` around Sponge's current position, filtered by `clamp_tank_position` and `wall_contact`, chosen via `arena.rng.choice`. Go matches Python.
3. **E (`319201`) & Soap (`319102`) Map Speed Buff (`10400233`) Interaction**:
   - Not mentioned in XML descriptions, Python applies a `1.15x` flight speed / `round(1000 / 1.15)` duration factor for `319201` when `self.has_buff(10400233, now)` is active, while explicitly excluding `319102` (soap). Go matches Python.
4. **E (`319201`) & Space (`319301`) Hit Stealthed Enemies**:
   - XML does not specify stealth interaction, and Python's `_area` intentionally does not check `is_area_targetable()`, allowing both skills to hit stealthed targets (`358902`). Go matches Python.
