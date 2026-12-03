# Falcon (`10000104`, `FalconActions`) 3-Way Logic Parity Report

- **Python Oracle**: `server/domain/actions/falcon_actions.py` (`FalconActions`)
- **Go Implementation**: `server-go/internal/domain/tanks/falcon.go` (`FalconBehavior`)
- **Go Tests**: `server-go/internal/domain/tanks/falcon_parity_test.go`
- **XML References**: `TankBaseTemplate_table.xml` (`10000104`), `SkillTemplate_table.xml` (`379100`, `379101`, `379201`, `379211`, `379301`, `379401`), `BuffTemplate_table.xml` (`379101..379413`)

---

## 1. Function Parity Table

| Python (`falcon_actions.py`) | Go (`falcon.go`) | Status | Notes |
|---|---|---|---|
| `FalconActions.__init__` | `newFalconBehavior`, `OnSpawn` | `match` | `mp`, `enhanced`, `precision_count`, `reload`, `dash`, `marks` initialized properly; `syncCooldownSlots` had non-deterministic map iteration (see Low finding). |
| `_cooldown(slot, changed)` | `emitCD`, `CooldownPacket` | `match` | Overrides slot 0 skill ID to `379211` when `enhanced > 0`, emits `S1579` when `changed && id == 1` else `S1572`. |
| `_resource(delta)` | `AddResource` -> `TankActor.AddMP` | `match` | Both clamp `[0, MaxMP]`, block only on `noel_box` / `NoelBoxID != 0`, and emit scene `MP` only on change. |
| `on_spawn(now)` | `OnSpawn` | `match` | Resets `MP`, reload/dash state + generation, `enhanced`, `precisionCount`; applies `379101..379106`; emits slot 0 `changed` cooldown + `MP` scene update. |
| `attr_bonus(attributes, now)` | `AttrBonus` | `match` | Adds `0.5 * (1 - HP/MaxHP)` for attr `5` (`iEgAtk`) and attr `28` (lifesteal) using APD Decimal `prec=60`, `ROUND_HALF_UP`. |
| `_reload(now)` | `startReload` | `match` | Guards `reloading || !Alive || MP >= 10`, queues `+1000ms` callback with generation check, applies `379114`. |
| `interrupt(now)` | `Interrupt` | `match` | Guards `!dashing`, clears dash + increments `dashGen`, calls `PrepareDisplacement(false, true)`, removes `379202` and `379207`. |
| `update(now)` | `Update` | `match` | Calls `startReload` (`SyncSpeed` / regen / guild handled in `TankActor.Update`). |
| `damage(raw, now, **kwargs)` | `TankActor.Damage` (`actor.go:2587`) | `match` | Sets `InverseArmor = true` at hit time when `Basic && attacker.HasBuff(379113, nowMS)`. |
| `_precision(now)` | `precision` | `match` | Checks active stack buff `379111/379121/379122`, removes all three, advances stack `1->2->3->4`, grants `379113` on 4th hit. |
| `on_bullet_hit(flight, target, now)` | `OnBulletHit` | `match` | Handles `379301` Space mark (`379302`/`379303`), basic `379111..379113` precision, `379211` 25% stun (`379212`), and up to 4 delayed (`+400ms`) mark explosions (`379321+idx`, buff swap `379303->379311->379312->379313`). |
| `on_target_death(target, now)` | `OnTargetDeath` | `match` | Deletes `target.ID` from `marks`. |
| `_radar(cast, now)` | `radarPulse` | `match` | Clears hidden traps (`ClearHiddenTraps(pos, 192)`) on enemies and applies `379411` + `379412` to alive enemies within `192px`. |
| `_event(now, kind, data)` | Queued closures (`startReload`, `Cast`, `OnBulletHit`, `queueRadar`) | `match` | `falcon_reload`, `falcon_dash`, `falcon_radar` (250ms ticks up to `end`, then `RemoveObject`), `falcon_explosion` (+400ms AoE energy damage). |
| `cast(slot, start, dest, target_id, now)` | `Cast` | `diff` | When `slot == 0 && MP < 10`, Python returns `self._reload(now)` without `_cooldown(0)`, whereas Go's `TankActor.executeCast` emits an extra `S1572` via `CooldownPacket` whenever `startReload` emits `S1558`. |
| — | `HandlesSlot0Cast` | `extra-in-go` | Required by `TankActor.executeCast` to prevent fallback to generic physical basic shot on rejected/reload slot-0 casts. |
| — | `ShiftDeadlines` | `extra-in-go` | Implements `arena.DeadlineShifter` to shift `marks[id].end` and `radars[id].end` on `Arena.ShiftAll`. |

---

## 2. Cross-Package Callers & Callees Audit

- **Shared `actor.go` hooks**:
  - `TankActor.DamageImmune` (`actor.go:933`): includes `t.HasBuff(379202, nowMS) || t.HasBuff(379207, nowMS)`, matching `tank_actions.py:973-974`.
  - `TankActor.Damage` (`actor.go:2504`): adds `0.25` to `incomingBonus` when `opts.Basic && target.HasBuff(379412, nowMS)`, matching `tank_actions.py:1214`.
  - `TankActor.Damage` (`actor.go:2587`): passes `InverseArmor: opts.InverseArmor || (opts.Basic && t.HasBuff(379113, nowMS))`, matching `FalconActions.damage`.
  - `TankActor.executeCast` (`actor.go:3539-3552`): checks `HandlesSlot0Cast()` on `false` return, and on `true` + `castEmitted` calls `clearPKSafe`, `CooldownPacket`, and stealth break (`510501`, `358902`).
- **Trap-clearing callees**:
  - `PeaBehavior.ClearHiddenTraps` (`pea.go:491`) and `SniperBehavior.ClearHiddenTraps` (`sniper.go:605`) both match the `interface{ ClearHiddenTraps(*arena.Arena, geometry.Point, float64) }` signature invoked by `FalconBehavior.radarPulse`.
- **TimeGoddess interaction**:
  - `timegoddess.go:336` skips `AddResource` for `ally.TankID == 10000104`, matching `timegoddess_actions.py:250`.
- **Kakashi borrowed E**:
  - `borrowed_e_rules.go:287-311` (`10000104` case) and `borrowedBasicActive` (`352-353`) mirror `borrowed_e_rules.py:195-214` and `kakashi_borrowing.py:78`.
- **Bot AI**:
  - `profiles_ai01_20.go:358` reads `target.HasBuff(379302, nowMS) && target.BuffSources[379302] == actor.ID` matching `bot_ai13.py:33`.

---

## 3. Go-vs-Python Findings

### Medium
1. **Spurious `S1572` Cooldown Packet on Reload-Triggering Slot 0 Cast (`falcon.go:287-290` + `actor.go:3543`)**
   - In Python (`falcon_actions.py:225-226`), `cast(0, ...)` when `self.mp < 10` returns `self._reload(now)` directly — emitting `[S1558(379114)]` only on the first reload trigger (and `[]` on subsequent presses while reloading), without calling `self._cooldown(0)`.
   - In Go (`falcon.go:287-290`), `Cast` calls `f.startReload(a, self, nowMS)` (which emits `S1558`) and returns `true`. `TankActor.executeCast` (`actor.go:3540-3545`) sees `castEmitted == true` and calls `CooldownPacket`, emitting an extra `S1572` packet that Python never emits.

### Low
2. **Non-Deterministic Map Iteration in `syncCooldownSlots` (`falcon.go:73`)**
   - `syncCooldownSlots` loops `for slot, skillID := range falconSlots` over a Go map. Although `NewTankActor` pre-populates `{0, 1, 2, 10}`, iterating over a fixed slice `[]int{0, 1, 2, 10}` ensures deterministic `OrderedMap` order even if constructed without pre-populated slots.

---

## 4. Fixes Applied

1. **`server-go/internal/domain/tanks/falcon.go`**:
   - Added `suppressCastCD bool` (reset in `OnSpawn` and at the top of `Cast`) so that when `slot == 0 && self.MP < 10` triggers a new reload (`!f.reloading && a.ActiveCaster == self`), `CooldownPacket` returns `nil` for that `executeCast` invocation instead of emitting a spurious `S1572` cooldown packet (matching `falcon_actions.py:225-226` returning `self._reload(now)` only).
   - Updated `syncCooldownSlots` to iterate deterministically over `[]int{0, 1, 2, 10}` instead of `range falconSlots`.
2. **`server-go/internal/domain/tanks/falcon_parity_test.go`**:
   - Added `TestFalconReloadOnlyCastNoCooldownPacketAndExact4MarkExplosions` covering:
     - 50% HP `AttrBonus` (`iEgAtk` = `336.25`),
     - reload-only slot 0 cast emitting only `S1558` (no `S1572`),
     - repeated slot 0 cast while reloading emitting 0 packets and preserving stealth `358902`,
     - `ShiftAll` across active reload,
     - bit-exact Space (`379301`) + 4 basic attacks -> 4 explosions HP progression (`2507.730`, `2164.117`, `1771.417`, `1329.629`, `838.753`) and `379111 -> 379121 -> 379122 -> 379113` precision stack progression,
     - Respawn state restoration (`MP=100`, `379101..379106`).
   - Verified with `gofmt -l`, `go build ./internal/domain/tanks`, `go vet ./internal/domain/tanks`, and `go test -v ./internal/domain/tanks -run "TestFalcon|TestGoldenDiffAll81M6Tanks/10000104_FalconActions"` (all PASS).

---

## 5. Shared-File Issues (Deferred to Phase 3 — Not Edited)

1. **`actor.go:1317-1321` (`TankActor.AttrBonus`)**: Iterates `for _, attr := range attrs` and sums `Behavior.AttrBonus` per element, whereas Python `FalconActions.attr_bonus` evaluates `if any(t in attributes for t in (5, 28)):` once per call. No current caller passes both `5` and `28` together (`iEgAtk` uses `{1, 5}`, lifesteal uses `{28}`), so there is no runtime divergence today.
2. **`actor.go:3543` (`TankActor.executeCast`)**: Unconditionally emits `CooldownPacket` whenever `Behavior.Cast` returns `true` and any packet/scene event was emitted, requiring behaviors whose `Cast` triggers a non-cooldown action (like Falcon's reload-only `slot == 0 && MP < 10`) to suppress `CooldownPacket` for that cast.

---

## 6. Known Python Bugs (ADR-0005 — Faithfully Preserved)

1. **`_resource` Stasis Check (`falcon_actions.py:31-32`)**: Checks only `getattr(self, 'noel_box', None)` rather than `self.in_stasis()`, so buff `357402` does not block MP changes in `_resource`. Go preserves this via `TankActor.AddMP` checking `t.NoelBoxID != 0`.
2. **R Radar 5000ms Zone & No Alive/Generation Guard (`falcon_actions.py:186-193, 288`)**: The `379402` radar zone persists for `5000ms` pulsing every `250ms` (with a final pulse at `due == end`), and continues pulsing even if Falcon dies or respawns.
3. **Explosion & Radar Target Filtering (`falcon_actions.py:160-164, 198-199`)**: Neither `_radar` nor `falcon_explosion` checks `not target.is_untargetable()` or `target.is_area_targetable()`, affecting untargetable/vanished alive enemies in range unless damage-immune/in stasis.
4. **Fixed `+450ms` E Empower Timer (`falcon_actions.py:264`)**: Empowerment (`379203`, `379204`, `379206`) always fires at `now + 450` regardless of actual dash duration (even for short dashes completing earlier).
5. **`379301` Explosion `power` Snapshot (`falcon_actions.py:106, 139`)**: Mark explosions scale from `flight['power']` captured when `379301` was cast, not Falcon's `iEgAtk` at basic hit or explosion time.

---

## 7. Skill Description vs Python Discrepancies

1. **`379100` (痕矢) Damage School**: XML states `伤害类型：无` and `(炮弹)普通炮弹，基础属性伤害`, whereas Python (`falcon_actions.py:236-247`) deals `school='energy'` damage scaling off `combat_stat('iEgAtk')`.
2. **`379201` (瞬袭猎影) Select Range & Stun Chance**: XML specifies `iSelectRange=300` alongside `iRange=336` and `有一定几率眩晕目标0.5秒`; Python clamps dash distance to `336` without a `300` select-range cap and hardcodes a `0.25` (25%) stun probability on `379211` hit (`falcon_actions.py:115`).
3. **`379301` (袭风隼) Projectile Width & Explosion Radius/Delay**: XML specifies `iWidth=96`; Python uses standard 36px `actor_contact` for the projectile, hardcodes a `192px` AoE radius with linear falloff `1 - 0.5 * dist / 192` (50%–100%), and detonates `400ms` after each basic hit.
4. **`379401` (凛寒凝视) Active Radar Duration**: XML states `使得隐形秒无处可遁持续3秒`, whereas Python spawns object `379402` for `5000ms` (`now + 5000`), pulsing `3000ms` buffs (`379411`, `379412`) every `250ms` (effective reveal/vulnerability window up to 8s).
