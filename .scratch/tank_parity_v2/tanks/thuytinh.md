# Parity Review Report: `thuytinh` (10000079 / `ThuyTinhActions`)

- **Python Oracle**: `server/domain/actions/thuytinh_actions.py`
- **Go Implementation**: `server-go/internal/domain/tanks/thuytinh.go`
- **Go Tests**: `server-go/internal/domain/tanks/thuytinh_parity_test.go`

## 1. Function Parity Table

| Python Function / Hook | Go Equivalent | Status | Notes |
|---|---|---|---|
| `ThuyTinhActions.__init__` | `newThuyTinhBehavior` | `match` | Initializes `freezeConsumed` and zeroed state (`ice`, `ready`, `waterWall`, `passiveReadyAt`). |
| `_cooldown(slot, changed)` | `CooldownPacket`, `emitCD` | `diff` | `emitCD` read `a.Clock.NowMillis()` instead of explicit `nowMS`. |
| `on_spawn(now)` | `OnSpawn` | `match` | Registers `passiveReadyAt`, applies `353111`, emits slot 1 CD (`changed=true`). |
| `_speed(now)` | `Speed` | `match` | Returns `0` when `t.ready != nil || t.ice != nil`, else `base`. |
| `blocked(action, now)` | `Blocked` | `match` | Returns `t.ready != nil`; `TankActor.Blocked` handles base stun/charm/root/stasis. |
| `cc_immune(now, slow=)` | `CCImmune` | `match` | Returns `t.ice != nil`; `TankActor.CCImmune` handles base immunities. |
| `reject_buff(row, source, now)` | `RejectBuff` | `match` | Rejects buffs from opposing camp while `t.ice != nil`. |
| `_end_ice(now)` | `endIce` | `match` | Clears `t.ice`, removes `353121..353125`, applies `353131`, calls `SyncSpeed`. |
| `commit_hp(hp, now, critical=)` | `PreventLethalHit` -> `OnBeforeCommitHP` | `diff` | Go used `PreventLethalHit`, skipping shield updates/breaks, lifesteal, `OnDamage`, `358902` break, `S1605` credit/crit, and direct `CommitHP(0)`. Replaced with `OnBeforeCommitHP`. |
| `interrupt(now)` | `Interrupt` | `match` | Clears `t.ready` + emits `1583` (`353301`), calls `endIce` if `!self.Alive`, calls `SyncSpeed`. |
| `update(now)` | `Update` | `match` | Calls `Interrupt` if `t.ready != nil && self.SkillSealed(a, 2, nowMS)`. |
| `_mark(target, now, count)` | `mark` | `diff` | Missing `if t.borrowed { return }` guard (`borrowed_e_rules.py:237` disables `_mark`). |
| `on_bullet_hit(flight, target, now)` | `OnBulletHit` | `match` | Calls `mark(..., 1)` when `!t.borrowed && proj.SkillTemplate == 353100`. |
| `_remove_wall(now)` | `removeWall` | `match` | Removes wall blocks (`destroyed=true`), prop (`destroyed=false`), buff `353501`, emits `emitCD(1, true)` & `emitCD(1, false)`. |
| `_create_wall(start, center, power, now)` | `createWall` | `diff` | Missing `MoveEvent` emission after re-clipping ongoing motion; `ClampTankPosition` called before rounding; NPC check omitted `NPCTemplateID != 0`. |
| `_event` (`thuy_ice`, `thuy_wall_end`, `thuy_space_cast`, `thuy_area`) | Queued closures in `OnBeforeCommitHP`, `createWall`, `Cast`, `HandleFlight` | `diff` | `HandleFlight` `!ok` branch did not unregister `proj.ID`; otherwise logic, tick intervals, and generation checks match. |
| `_flight(flight, now)` | `HandleFlight` | `match` | Handles `353301` flight until `Finish`, emits `BlownBullets`, spawns `353301` object, schedules 8x500ms `thuy_area` ticks. |
| `cast(slot, start, dest, target_id, now)` | `Cast` | `match` | Slots `{0, 1, 2, 10}`, range/inside/self-pos validation, E cancel (`353501`), CDR, `endIce` on skill cast, R freeze bonus + CD reset, Space 50ms ready windup. |

## 2. Go-vs-Python Findings

### High
1. **`PreventLethalHit` used instead of `OnBeforeCommitHP`** (`thuytinh.go:152-183` vs `thuytinh_actions.py:56-68`):
   - `actor.go:2661-2666` returns `HitOutcome{}, nil` immediately when `PreventLethalHit` returns `true`, bypassing `target.Shields` updates, `ShieldPacket`, `OnShieldBreak`, attacker `lifesteal`, `HasDamageCredit`, `critDisplay`, `358902` stealth break, and `OnDamage`/`OnBasicDamage`/`OnSkillDamage`. It also fails to intercept direct `CommitHP(0)` calls.
   - Python overrides `commit_hp`, which runs inside `damage()` after shield updates and before post-commit hooks (`on_shield_break`, `lifesteal`, `on_damage`).
2. **Missing `t.borrowed` guard in `t.mark`** (`thuytinh.go:202` vs `borrowed_e_rules.py:237`):
   - `borrowed_e_rules.py` disables `_mark` for `10000079` when Kakashi borrows ThuyTinh's E. In Go, `createWall` calls `t.mark(a, self, target, 2, nowMS)` without checking `t.borrowed`, leaking 2 passive marks on borrowed E.
3. **Missing `MoveEvent` when `createWall` clips ongoing motion** (`thuytinh.go:370-374` vs `thuytinh_actions.py:214`):
   - `target.SetMotion(..., 8, kind, nowMS)` intentionally skips emitting a `MoveEvent` when `dir == 8` (`actor.go:645`). Python explicitly appends `target._move_event(clipped, speed, kind)`, which Go omitted.

### Medium
4. **`emitCD` uses `a.Clock.NowMillis()` instead of `nowMS`** (`thuytinh.go:99` vs `thuytinh_actions.py:24`):
   - Passing `nowMS` explicitly ensures `HasBuff(353501, nowMS)` uses the authoritative tick/input timestamp rather than `a.Clock`.

### Low
5. **Minor parity details in `createWall` and `HandleFlight`**:
   - `createWall` (`thuytinh.go:282-284`) clamps before rounding instead of rounding first and calling `ClampTankPositionInt`.
   - `createWall` (`thuytinh.go:311`) checks `target.IsNPC || target.IsSummon` without checking `target.NPCTemplateID != 0`.
   - `HandleFlight` (`thuytinh.go:404-406`) does not call `ar.UnregisterProjectile(proj.ID)` if `!ok`.

## 3. Fixes Applied
- Replaced `PreventLethalHit` with `OnBeforeCommitHP` in `thuytinh.go`, matching Python `commit_hp` (quantizing `hp` to check `<= 0` while `self.HP > 0`, guarding `!t.borrowed`).
- Added `if t.borrowed { return }` at the start of `t.mark`.
- Added `arena.MoveEvent` emission for `clipped2` after `target.SetMotion` in `createWall`.
- Updated `emitCD` signature to accept `nowMS int64` and check `self.HasBuff(353501, nowMS)`.
- Updated `createWall` to round candidate block centers before `ClampTankPositionInt` and check `target.NPCTemplateID != 0`; updated `HandleFlight` to unregister projectile if owner is missing.
- Added comprehensive E2E lifecycle tests in `server-go/internal/domain/tanks/thuytinh_parity_test.go` covering `C510`/`C503`, 5-mark freeze + 4s immunity, R freeze bonus + 1-per-freeze CD reset, E wall + push + motion-clip `MoveEvent` + recast cancel, Space 50ms windup + interrupt/seal + 8-tick whirlpool DoT/slow/heal, Ice Heart lethal save (including shield break, lifesteal, credit, voluntary skill break, 15s CD), Kakashi borrowed E `_mark` suppression, and `ShiftAll` pause/resume.

## 4. Shared-File Issues (Deferred)
1. `server-go/internal/domain/arena/actor.go` & melee tanks (`sniper.go`, `kirito.go`, `laclongquan.go`, `luffy.go`, `saitama.go`, `deadpool.go`, `pumpkin.go`): `TankActor` lacks `WaterMotionReclip` (`water_motion_reclip` / `accept_water_reclip`) to track `kind == 1` dash lineage across water-wall re-clipping.
2. `server-go/internal/domain/arena/arena.go:462-470`: `Arena.AddObjectWithType` hardcodes `hp=0, maxHP=0` in `EncodeSpawnObject`, whereas Python `thuytinh_actions.py:173` packs `hp=-1, maxHP=-1` for `353201` wall blocks.
3. `server-go/internal/domain/arena/actor.go:3543`: `executeCast` emits an extra `CooldownPacket` after `Behavior.Cast` returns `true` (duplicate of `emitCD(..., false)`).

## 5. Known Python Bugs (ADR-0005)
1. `thuytinh_actions.py:339`: `freeze_consumed_version` is stored on `target` rather than per-caster; ported as `t.freezeConsumed[target.ID]` in Go (identical in standard 1-per-team play).
2. `thuytinh_actions.py:125, 250, 329`: AoE loops in `_create_wall`, `thuy_area`, and `cast(10)` do not check `target.is_area_targetable()`, only `target.alive and target.camp != self.camp`. Ported faithfully in Go.

## 6. Skill Description vs Python Discrepancies
1. **Ice Heart duration/heal/cooldown**: `SkillTemplate[353101]` (`szDesc`) and `BuffTemplate[353121..353125]` list 3s freeze, 30% heal (5% per 0.5s), and 25s cooldown; however `SkillTemplate[353111]` (`szDesc`) and Python (`thuytinh_actions.py:59-66, 223`) use 2s (`2000ms`), 15% heal (4 ticks of `3.75%`), and 15s (`15000ms`) cooldown.
2. **Basic attack map-ammo exclusion**: `SkillTemplate[353101]` (`szDesc`) states ThuyTinh's basic attack cannot gain triple-shot or scattershot effects, whereas Python `map_objects.py:597` only excludes `386100` (Tsubasa) and does not exclude `353100`.
3. **R frozen condition**: `SkillTemplate[353101]` (`szDesc`) says bonus damage applies to any frozen enemy, whereas Python (`thuytinh_actions.py:338`) checks only ThuyTinh's own freeze buff `353205`.
4. **Space whirlpool heal scaling**: `SkillTemplate[353301]` (`szDesc` plain text) reads "50% HP", whereas raw XML `#EN_50%_ER` and Python (`thuytinh_actions.py:269`) heal `50%` of Energy Attack (`iEgAtk`).
