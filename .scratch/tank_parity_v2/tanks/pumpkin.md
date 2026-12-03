# Tank Parity Review: pumpkin (10000052 / PumpkinActions)

- **Python oracle**: `server/domain/actions/pumpkin_actions.py`
- **Go implementation**: `server-go/internal/domain/tanks/pumpkin.go`
- **Go parity test**: `server-go/internal/domain/tanks/pumpkin_parity_test.go`
- **Cross-file references inspected**:
  - `server/domain/battle/tank_actions.py` (`_buff` `327113` 6-stack override, `damage_immune` `327222`, `commit_hp`, `shoot`, `on_target_death`, `sync_speed`)
  - `server/domain/battle/battle_runtime.py` (`_water_blocked_flight`, `_aquaman_absorbs`, `tick`)
  - `server/domain/battle/melee_common.py` (`prepare_displacement`, `accept_water_reclip`, `aimed`, `enemies`)
  - `server/domain/battle/map_objects.py` (`MapObject.__init__` sets `npc_template` on all map objects including turrets)
  - `server/domain/actions/hulu_actions.py` (`HuluTurret._respawn`), `server/domain/actions/wolf_actions.py` (`taunt_mobile`, `taunt_attack`)
  - `server/domain/bots/bot_ai.py` (`observable`, `team_visible`)
  - `server-go/internal/domain/arena/actor.go`, `server-go/internal/domain/arena/arena.go`, `server-go/internal/domain/arena/packets.go`, `server-go/internal/domain/arena/map_objects.go`
  - `server-go/internal/domain/tanks/wolf.go`, `server-go/internal/domain/tanks/thuytinh.go`, `server-go/internal/domain/tanks/noel.go`

## 1. Function Parity Table

| Python (`PumpkinActions` / `PumpkinGhost`) | Go (`PumpkinBehavior` / `PumpkinGhostBehavior`) | Status | Notes |
|---|---|---|---|
| `PumpkinActions.__init__` | `newPumpkinBehavior` | match | Initializes `eCount=2`, `eNextCharge` zero, `ready=nil`, `volley=nil`. |
| `PumpkinActions._cooldown` | `CooldownPacket` / `emitCD` / `syncECharge` | diff | `emitCD` suppressed `S1572` whenever `a.ActiveCaster == self`, dropping E charge regen in `Update` (`CurrentSlot == -1`) and `Interrupt` during own cast; `syncECharge` iterated Go `map` `pumpkinSlots` in non-deterministic order. |
| `PumpkinActions.on_spawn` | `OnSpawn` | match | Registers `eNextCharge`, clears `ready`/`volley`, syncs `Cooldowns`, applies `327102`. |
| `PumpkinActions._speed` | `Speed` | match | Returns `0` while `p.ready != nil`, else `base`. |
| `PumpkinActions.blocked` | `Blocked` | match | Returns `p.ready != nil`. |
| `PumpkinActions.interrupt` | `Interrupt` (+ `OnDeath`) | diff | Relied on `emitCD` for slot 10 when `!self.Alive && p.volley != nil`; otherwise matches (`1583` for `327301`, `10000` CD on R, `SyncSpeed`). |
| `PumpkinActions.on_control` | `OnControl` | match | Interrupts `ready` on harmful effect types `30`, `35`, `66`. |
| `PumpkinActions.update` | `Update` | diff | Charge loop matches (`min(2, eCount+1)`, `SkillCooldown(a, 8000, -1)`), but `emitCD(a, self, 1)` was silently dropped because `Arena.Step` sets `a.ActiveCaster = actor`. |
| `PumpkinActions._summon_stats` | `summonStats` | match | Snapshots 6 combat stats, sets `iHp = MaxHP * 0.5`, `iSpeed=150`, `iFireInterv=1500`, `nFireRange=96`. |
| `PumpkinActions.on_target_death` | `OnTargetDeath` | diff | Commit `5746057b` dropped `!victim.IsNPC` and allowed `IsMapTurret` to trigger passive; Python checks `target.info.get('npc_template')` which excludes all NPCs, summons, map objects, and turrets. Also `minOwner` omitted `NPCTemplateID == 0`. |
| `PumpkinActions._spawn_ghost` | `spawnGhost` | diff | Missing `IsNPC: true` in `SummonConfig` (causing `TeamVisible` to treat ghost as a scout and `AddActor` to set `BasicSkillID`); `hpDec` should parse `stats["iHp"]` rather than re-multiplying `owner.MaxHP` at portal spawn time. |
| `PumpkinActions._explosion` | `portalExplosion` | match | Distance-scaled `[1.11, 7.77]` energy damage in `192px`, buff `327302`, object `327303`, 6 portal ghosts at `+1s..+6s`, removes `327303` as expired at step 6. |
| `PumpkinActions._flight` (`327100`) | `HandleFlight` (`327100`) | match | Returns `false` to use default `FlightStep`. |
| `PumpkinActions._flight` (`327201`) | `HandleFlight` (`327201`) | diff | Missing `CheckAbsorbed` and `WaterWallRects` interception during flight (`battle_runtime.py:449-480, 574-595`); trap polling/TTL/object spawn match. |
| `PumpkinActions._flight` (`327411`) | `HandleFlight` (`327411`) | diff | Only checked `CheckAbsorbed` on contact (missing mid-flight check before `EncodeRetarget`) and omitted `WaterWallRects` block check. |
| `PumpkinActions._flight` (`327301`) | `HandleFlight` (`327301`) | diff | Did not clamp step timestamp `stepMS` on water-wall contact like `battle_runtime.py:477`. |
| `PumpkinActions._event` (`pumpkin_trap`, `pumpkin_push`) | `pollFn`, `pushStep` | diff | `pushStep` cannot handle ThuyTinh `accept_water_reclip` because shared `thuytinh.go`/`actor.go` lack `water_motion_reclip` (see Shared-File Issues). Trap heal/damage/knockback/wall-stun/actor-stun match. |
| `PumpkinActions._event` (`pumpkin_volley`, `pumpkin_ready`, `pumpkin_portal`, `pumpkin_spawn`) | `Cast` closures / `portalExplosion` | match | Same generation/pointer guards, intervals (`500`, `1000`), and effects. |
| `PumpkinActions.cast` | `Cast` (+ `HandlesSlot0Cast`, `IsReady`) | match | All slot guards, CDs, E charge debit, Space windup + `Ready:1` skill event, R buffs `327401`/`327402` + volley match. |
| `PumpkinGhost.__init__` / `snapshot` / `on_spawn` | `PumpkinGhostBehavior.OnSpawn` | match | Sets `Stats`, `HP`/`MaxHP`, `LastSpeed=150`, `LastInterval=1500`, emits `S1556` (`20001`), applies `327122`, schedules `pumpkin_decay` (`1000ms`) and `pumpkin_ai` (`100ms`). |
| `PumpkinGhost.taunt_mobile` | *(missing)* | missing-in-go | `PumpkinGhostBehavior` lacks `TauntMobile() bool` (`true`), preventing Wolf Space taunt from pulling ghosts. |
| `PumpkinGhost.taunt_attack` | *(missing)* | missing-in-go | `PumpkinGhostBehavior` lacks `TauntAttack(a, target, nowMS)`, preventing Wolf Space taunt from forcing ghosts to fire `327112`. |
| `PumpkinGhost.sync_speed` | *(none — shared `actor.go`)* | diff | Python overrides `sync_speed` to `[]`; Go `actor.go` always runs `TankActor.SyncSpeed` (see Shared-File Issues). |
| `PumpkinGhost.commit_hp` / `pumpkin_death` | `PumpkinGhostBehavior.CommitHP` | diff | Queued `pumpkin_death` callback should guard `ar.Finished()` before emitting `SkillEvent{327121}`. |
| `PumpkinGhost._event` (`pumpkin_ai`) | `aiFn` in `OnSpawn` | diff | Target filter checked only `ar.TeamVisible` and omitted `observable(arena, self, t, now)` (`pumpkin_actions.py:588`). |
| `PumpkinGhost._flight` (`327112`) | `PumpkinGhostBehavior.HandleFlight` | diff | Missing `CheckAbsorbed` / `WaterWallRects` check matching `battle_runtime.py:449-595`. |

## 2. Go-vs-Python Findings

### High
1. **`emitCD` suppresses `S1572` whenever `a.ActiveCaster == self` (`pumpkin.go:132-135`)**:
   - `Arena.Step` (`arena.go:926`) sets `a.ActiveCaster = actor` and `a.CurrentSlot = -1` before calling `actor.Update(a, nowMS)`.
   - Because `emitCD` returns early when `a.ActiveCaster == self`, E charge regeneration in `Update` (`p.emitCD(a, self, 1)`) never emits `S1572`, and `Interrupt` during `self`'s own cast of another slot (`0/1/2`) would suppress `S1572` for slot `10`.
   - Fix: gate on `if a.ActiveCaster == self && a.CurrentSlot == slot { return }`.
2. **`OnTargetDeath` allows `IsNPC` and `IsMapTurret` to trigger passive ghost spawn (`pumpkin.go:197-210`)**:
   - Python `pumpkin_actions.py:88` returns `[]` whenever `target.info.get('npc_template')` is truthy. In Python `map_objects.py:44`, all map objects—including turrets (`map_turret=True`)—have `npc_template` set.
   - Go `pumpkin.go:198-199` (changed in commit `5746057b`) omitted `!victim.IsNPC` and exempted `victim.IsMapTurret`, spawning ghosts from enemy turrets and non-summon NPCs. `minOwner` also lacked `!cand.NPCTemplateID != 0`.
   - Fix: reject `victim.IsNPC || victim.IsSummon || victim.IsMapObject || victim.IsBase || victim.NPCTemplateID != 0`, and check `cand.NPCTemplateID == 0` in `minOwner`.
3. **`spawnGhost` omits `IsNPC: true` in `arena.SummonConfig` and ignores `stats["iHp"]` (`pumpkin.go:224-238`)**:
   - Python `PumpkinGhost` has `npc_template=20001`. Without `IsNPC: true`, `arena.TeamVisible` (`arena.go:520`: `!scout.IsNPC`) treats the ghost as a tank scout, and `arena.AddActor` (`arena.go:389`) assigns `BasicSkillID = 327100`.
   - `hpDec` was recalculated from `owner.MaxHP * 0.5` at spawn time instead of reading the snapshot `stats["iHp"]`.
4. **`PumpkinGhostBehavior` AI (`aiFn`) omits `observable(arena, self, t, now)` (`pumpkin.go:761-763`)**:
   - Python (`pumpkin_actions.py:588`) targets enemies satisfying `observable(self.arena, self, t, now) or team_visible(self.arena, self, t, now)`.
   - Once `IsNPC: true` is set on `PumpkinGhost`, `ar.TeamVisible` excludes the ghost as a scout, so if the owner Pumpkin is dead or distant, `aiFn` would fail to detect enemies right beside the ghost.
5. **`PumpkinGhostBehavior` lacks `TauntMobile() bool` and `TauntAttack(...)` (`pumpkin_actions.py:468, 531-555`)**:
   - Wolf's Space taunt (`wolf.go:385, 423`) checks `TauntMobile()` to pull NPCs/summons and `TauntAttack()` to force basic attacks. Without these methods on `PumpkinGhostBehavior`, Wolf taunt neither pulls ghosts nor forces them to fire `327112`.

### Medium
6. **Bullet absorption & water-wall blocking gaps on `327411`, `327201`, `327301`, `327112` (`pumpkin.go:244-453, 832-854`)**:
   - In Python `battle_runtime.py:449-480, 574-595`, `_aquaman_absorbs` and `_water_blocked_flight` run on every `kind == 'bullet'` projectile step.
   - `327411` only checked `CheckAbsorbed` inside `CircleContact` (missing mid-flight absorption before `EncodeRetarget`) and never checked `WaterWallRects`.
   - `327201` never checked `CheckAbsorbed` or `WaterWallRects`.
   - `327301` did not clamp `stepMS` on water-wall hit before checking `ActorContact`.
   - `327112` never checked `CheckAbsorbed` or `WaterWallRects`.
7. **Non-deterministic map iteration in `syncECharge` (`pumpkin.go:85`)**:
   - `for s, sk := range pumpkinSlots` inserts into `self.Cooldowns` (`OrderedMap`) in random map order. Fix: iterate `[4]int{0, 1, 2, 10}`.
8. **Missing `ar.Finished()` guard in `PumpkinGhostBehavior.CommitHP` explosion callback (`pumpkin.go:816`)**:
   - If the match finishes during `handleDeath`, the queued callback at `nowMS` should return early without emitting `SkillEvent{327121}`.

### Low
9. None beyond the above.

## 3. Fixes Applied
Applied in `server-go/internal/domain/tanks/pumpkin.go` and `server-go/internal/domain/tanks/pumpkin_parity_test.go`:
- `emitCD`: changed guard from `a.ActiveCaster == self` to `a.ActiveCaster == self && a.CurrentSlot == slot` so `Update` E-charge regeneration (`CurrentSlot == -1`) and `Interrupt` during another slot's cast emit `S1572`.
- `syncECharge`: iterate `[4]int{0, 1, 2, 10}` deterministically instead of Go map `pumpkinSlots`.
- `OnTargetDeath`: restored Python `npc_template` exclusion (`victim.IsNPC || victim.IsSummon || victim.IsMapObject || victim.IsBase || victim.NPCTemplateID != 0`) and checked `cand.NPCTemplateID == 0` in `minOwner`.
- `spawnGhost`: set `IsNPC: true` in `SummonConfig` and parsed `stats["iHp"]` when present.
- `PumpkinGhostBehavior`: added `selfID`, implemented `TauntMobile() bool` and `TauntAttack(a, target, nowMS)` (used by both Wolf taunt and `aiFn`), added `pumpkinGhostObservable` alongside `ar.TeamVisible` in `aiFn`, guarded `ar.Finished()` in `CommitHP` explosion callback, and added `CheckAbsorbed` + `WaterWallRects` checks in `HandleFlight` (`327201`, `327411`, `327301`, `327112`) including `stepMS` water-wall truncation for `327411` and `327301`.
- Updated `pumpkin_parity_test.go` turret death expectation (`0` ghosts, matching Python) and added `TestPumpkinETrapHealDamageKnockbackStunAndExpiry`, `TestPumpkinSpaceWindupInterruptPortalAndGhosts`, `TestPumpkinRVolleyHealWaterBlockCDAndDeathInterrupt`, and `TestPumpkinGhostObservableAITauntAndDecayExplosion` (plus `ShiftAll` pause/resume checks in E-charge, trap TTL, and portal spawn).
- Verification: `gofmt -l` clean, `go build ./internal/domain/tanks` succeeded; `go test ./internal/domain/tanks -run '^TestPumpkin'` could not link `tanks_test` solely due to sibling `quanvu_parity_test.go:634,657` compile errors in the parallel batch.

## 4. Shared-File Issues (deferred to Phase 3)
1. **`accept_water_reclip` (`server/domain/battle/melee_common.py:45-66`, `thuytinh_actions.py:193-215`)**: Neither `thuytinh.go` nor `actor.go` records `water_motion_reclip` metadata when a ThuyTinh water wall clips an active knockback (`kind=1`), so `pushStep` (`pumpkin.go:462`) returns early on `tgt.Motion != push.motion` instead of rebasing onto the water-clipped segment and applying wall stun (`327231`).
2. **`PumpkinGhost.sync_speed` (`pumpkin_actions.py:494-495` -> `[]`)**: `TankActor.SyncSpeed` (`actor.go:1729`) has no `Behavior` opt-out interface, so slowing/stunning/rooting a `PumpkinGhost` to 0 speed in Go applies `50353` and emits `S1554`/`S1560`, unlike Python.
3. **`Arena.TeamVisible` (`arena.go:508-538`)**: Go's `TeamVisible` does not check Map 1/40 bush concealment (`VisibleFrom`) or exclude non-turret/non-barrier `map_object` targets as `bot_ai.py:team_visible` does.

## 5. Known Python Bugs (ADR-0005)
- `PumpkinGhost._respawn` is GC-only (never respawns), and `PumpkinActions.interrupt` only resets R cooldown if `!self.alive and self.volley`, leaving R cooldown untouched on non-lethal interrupts (already ported faithfully).
- `327301` explosion distance scaling measures `min(960, dist(flight['start'], explosion_pos))` once per explosion rather than per-target distance to Pumpkin's current position.

## 6. Skill Description vs Python Discrepancies
1. **`327100` (Basic Attack)**: XML `szDesc` says `伤害类型：无`, whereas Python (`pumpkin_actions.py:418, 429`) deals `100% iEgAtk` **energy** damage (`school='energy'`).
2. **`327101` (Passive) & `327113` (Ghost Slow) & `327401` (R Passive Claim)**:
   - XML `327101` `szDesc` describes ghost slow as **20% for 1s**, whereas `BuffTemplate_table.xml` `327113` is **25% base + 5%/stack for 1.5s** (`iStackCount=5`, overridden to **6 stacks / 50% max** in `tank_actions.py:632`).
   - XML `327401` `szDesc` claims R grants a passive upgrade (ghost HP `50% -> 100%` and slow `25% -> 50%` over 1.5s), whereas Python has no R passive upgrade: ghost HP is always `50%` (`self.max_hp * D('.5')`) and `327113` slow is always `25%..50%` for `1.5s` from level 1.
   - XML `327101` says "when an enemy dies" without stating exclusions; Python excludes any actor with `npc_template` (turrets, map objects, summons, PvE NPCs).
3. **`327122` (Ghost Decay)**: XML `szBuffDesc` says `每秒失去100点生命值`, whereas `fFixParam='-0.125'` and Python `pumpkin_decay` deduct `12.5%` of `max_hp` per second (forcing `0` at tick 120).
4. **`327301` (Space)**: XML `szDesc` says final damage depends on distance between the target and Pumpkin at explosion time (`爆炸时目标和南瓜车的直线距离`), whereas Python scales by `dist(flight['start'], explosion_pos)` clamped to `960`.
5. **`327411` (R Projectile)**: XML `327411` `szDesc` states `129%` energy damage, whereas XML `327401` `szDesc` and Python use `65%` energy damage (`cast['power'] * D('.65')`) plus `5%` missing-HP heal.
