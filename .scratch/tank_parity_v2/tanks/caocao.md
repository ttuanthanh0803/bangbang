# Tank Parity Review: `caocao` (`10000091` / `CaoCaoActions`)

- **Python oracle**: `server/domain/actions/caocao_actions.py` (`CaoCaoActions`)
- **Go implementation**: `server-go/internal/domain/tanks/caocao.go` (`CaoCaoBehavior`)
- **Go tests**: `server-go/internal/domain/tanks/caocao_parity_test.go`
- **Cross-references audited**:
  - `server/domain/battle/tank_actions.py` (`_speed`: 427; `blocked`: 519; `skill_sealed`: 549; `_buff`/`on_control` special-silence tank `10000091`: 696; `sync_speed`: 707; `damage`: 1250-1251 `redirect_damage`, 1305-1307 `caocao_hostage` damage credit)
  - `server/domain/battle/battle_runtime.py` (`SUPPORTED_TANKS`: 10000091)
  - `server/domain/battle/melee_common.py` (`enemies`, `aimed`, `prepare_displacement`)
  - `server/domain/battle/borrowed_e.py` (`caocao_hostage` in `SHARED`)
  - `server/domain/actions/daredevil_actions.py` (`caocao_hostage` credit propagation)
  - `server/domain/bots/bot_ai17.py`, `bot_ai.py` (`team_visible`)
  - `server-go/internal/domain/arena/actor.go`, `server-go/internal/domain/arena/arena.go`, `server-go/internal/domain/tanks/kit_helpers.go`, `server-go/internal/domain/bots/profiles_ai01_20.go`
  - `data/xmlpack/SkillTemplate_table.xml` (`366100`, `366101`, `366201`, `366301`, `366401`, `366501`, `366601`, `366701`)
  - `data/xmlpack/BuffTemplate_table.xml` (`366101`..`366104`, `366202`, `366301`, `366302`, `366401`..`366404`, `366601`, `366801`..`366811`, `366901`)

---

## Function Parity Table

| Python (`CaoCaoActions`) | Go (`CaoCaoBehavior`) | Status | Notes |
|---|---|---|---|
| `SLOTS` | `caoCaoSlots` | `match` | `{0:366100, 1:366201, 2:366301, 10:366401}` |
| `__init__` | `NewCaoCaoBehavior` | `match` | `ready=dash=aura=hostage=nil`, `passiveDamage=0`, `passiveReadyAt=0` |
| `_cooldown(slot, changed)` | `CooldownPacket`, `emitCD` | `match` | Emits S1572 (`EncodeCooldown`) with `count=-1`, `owner=self.ID`; `syncCooldownSlots` used `range map` (fixed to deterministic `{0,1,2,10}`) |
| `on_spawn(now)` | `OnSpawn` | `match` | Registers `passiveReadyAt`, clears state/timers, syncs slots, applies `366101` and `366102` |
| `blocked(action, now)` | `Blocked` | `match` | Blocks when `ready != nil || dash != nil || hostage != nil` or `BaseBehavior.Blocked` |
| `_speed(now)` | `SpeedOverride` | `match` | Returns `(0, true)` when `ready != nil || dash != nil || hostage != nil` |
| `_start_aura(now)` | `startAura` | `match` | Extends `aura.end` to `now+5000` if `aura.end >= now`, else creates/registers new `caoAura` and queues `+500`; applies `366401..366404` |
| `on_damage(...)` | `OnDamage` | `match` | Accumulates `hp_loss` when `now >= passiveReadyAt`; subtracts `0.3*maxHP`, sets `passiveReadyAt=now+15000`, applies `366103`/`366104` |
| `on_skill_damage(...)` | `OnSkillDamage` | `match` | Restores `0.03*maxHP` when `Alive`, `hp_loss > 0`, and `HasBuff(366103)` |
| `on_target_death(target, now)` | `OnTargetDeath` | `diff` | Kill trigger only checked `!target.IsNPC`, omitting `NPCTemplateID == 0 && !IsSummon && !IsMapObject && !IsBase && !IsRobo` (`not target.info.get('npc_template')`) |
| `_release(now)` | `release` | `match` | Clears `hostage` and target `CaoCaoHostage*`, removes `366806..366811` / `366301,366601,366801..366805`, applies `366901` if alive, syncs speeds |
| `redirect_damage(amount, school, now)` | `RedirectDamage` | `match` | Releases if hostage invalid/expired; splits `half = amount / 2` (`Reflected=true, ResolvedDamage=half`) onto hostage, returns `amount - half` |
| `interrupt(now)` | `Interrupt` | `diff` | Clears `ready` (`S1583` 366301) and `dash` (`StopPosition`, `366302`), clears `aura` & releases `hostage` if `!Alive`, syncs speed; `emitMoveScene` used `Direction=0` instead of `8` |
| `on_control(source, template, now)` | `OnControl` | `match` | Interrupts `ready`/`dash` on `nEffectType` in `(30,35,66)` when `fEffectValB == 0 || (fEffectValB & 4) != 0` |
| `_hold(cast, target, now)` | `hold` | `diff` | Checked `b.SourceID == tgt.ID` when stripping `nEffectType == 54` buffs instead of stripping all `nEffectType == 54` buffs on `tgt`; `emitMoveScene` used `Direction=0` instead of `8` |
| `_flight(flight, now)` (`366201`) | `HandleFlight` | `diff` | Missing `!tgt.IsAreaTargetable(a, nowMS)` filter (`enemies(self, area=True)`); `SetMotion(..., dir=0)` + `emitMoveScene` emitted duplicate `MoveEvent`s with `Direction=0` instead of `8` |
| `_event(..., 'cao_aura', ...)` | `stepAura` | `diff` | Missing `!tgt.IsAreaTargetable(ar, dueMS)` filter; `cur.PositionAt(dueMS)` hoisted outside AoE loop; missing `!tgt.IsBase && !tgt.IsRobo` in heal check |
| `_event(..., 'cao_ready', ...)` | `Cast` slot 2 callback | `diff` | Missing `cast.generation != cur.Generation` guard; `SetMotion(..., dir=0)` + `emitMoveScene` emitted duplicate `MoveEvent`s with `Direction=0` instead of `8` |
| `_event(..., 'cao_dash', ...)` | `stepDash` | `match` | Checks `dash == cast`, alive/target valid, `<= 72px` -> `hold`, `dueMS >= min(cast.end, Motion.End)` -> `Interrupt`, else requeues `+20ms` |
| `_event(..., 'cao_hostage', ...)` | `stepHostage` | `match` | Checks `hostage == cast`, alive/target valid, deals `0.2*power` physical periodic damage, 12 ticks at `250ms`, then calls `release` |
| `cast(slot, start, dest, target, now)` | `Cast` | `diff` | Slot 2 had extra `cand.HasBuff(366801, nowMS)` check and omitted `!cand.IsBase && !cand.IsRobo` |

---

## Go-vs-Python Findings

### High
1. **Missing `IsAreaTargetable` check in `HandleFlight` (`caocao.go:278`) and `stepAura` (`caocao.go:130`)**
   - Python `caocao_actions.py:203, 232` uses `enemies(self, area=True)` (`melee_common.py:79-86`), which requires `a.is_area_targetable()` (excluding stasis, `untargetable`, and `358902` stealth without true sight type `32`).
   - Go omitted `!tgt.IsAreaTargetable(...)` in both `HandleFlight` (E 366201) and `stepAura` (R/passive 366401), causing both AoEs to hit stealthed, untargetable, and stasis targets. (`caocao_parity_test.go:97-107` also carried an inverted assertion expecting E to hit a `358902` stealthed target.)

2. **`hold()` only removes `nEffectType == 54` buffs where `b.SourceID == tgt.ID` (`caocao.go:338-342`)**
   - Python `caocao_actions.py:167-172` checks `owner == target.id` in `arena.active_buffs` — where `owner` is the **buff holder**, not the caster (`buff_sources`). Thus Python removes ALL `nEffectType == 54` CC-immunity buffs on `target`, including ally-granted ones.
   - Go mistranslated `owner == target.id` as `b.SourceID == tgt.ID`, leaving ally-applied `nEffectType == 54` buffs intact and allowing them to block `366803` (silence) and `366804` (stun).

### Medium
3. **Duplicate `MoveEvent`s and wrong `Direction` (`0` instead of `8`) in `HandleFlight`, `Cast` slot 2 dash, `hold`, and `Interrupt` (`caocao.go:237, 294, 297, 356, 357, 472, 479`)**
   - Python `combat_protocol.py:33` always encodes `move_event` with `Direction = 8`, and `_set_motion` emits no move packet.
   - Go passed `dir = 0` to `SetMotion` (which queues a `MoveEvent` at `start` with `Direction = 0`) and then called `emitMoveScene` (which queues a second `MoveEvent` at `dest` with `Direction = 0`).

4. **`OnTargetDeath` kill trigger (`366102`) only checks `!target.IsNPC` (`caocao.go:220`)**
   - Python `caocao_actions.py:82` checks `not target.info.get('npc_template')`, which excludes summons, map objects, bases, and robos as well as NPCs.
   - Go only checked `!target.IsNPC`, allowing non-NPC summons (`IsSummon == true, IsNPC == false`) to trigger `startAura`. Same completeness fix applied to `stepAura` heal (`tgt.IsBase`, `tgt.IsRobo`) and `Cast` slot 2 target filter.

5. **Extra `cand.HasBuff(366801, nowMS)` check in `Cast` slot 2 (`caocao.go:401`)**
   - Python `caocao_actions.py:327-328` checks `enemy.has_buff(366806, now) or getattr(enemy, 'caocao_hostage', None)`. It does not check `366801`.

6. **AoE re-entrancy & generation check (`caocao.go:128, 461`)**
   - `stepAura` hoisted `cur.PositionAt(dueMS)` outside the loop, whereas Python `caocao_actions.py:233` evaluates `self.position_at(now)` per target.
   - `cao_ready` callback did not re-check `cast.generation != cur.Generation`.

### Low
7. **`range map` in `syncCooldownSlots` (`caocao.go:57`) and minor defensive checks (`OnControl`, `OnDamage`, `release`)**
   - `syncCooldownSlots` iterated `caoCaoSlots` via `range map`. Replaced with deterministic `[]int{0, 1, 2, 10}`.
   - `OnControl` now falls back to `buff.EffectType` when XML lookup is absent; `OnDamage` checks `!t.passiveReadyAt.Active || nowMS >= t.passiveReadyAt.AtMS`; `release` calls `self.SyncSpeed(a, nowMS)` at exit matching Python's final `+ self.sync_speed(now)`.

---

## Fixes Applied
- `server-go/internal/domain/tanks/caocao.go`:
  - Added `!tgt.IsAreaTargetable(...)` checks in `HandleFlight` (`366201`) and `stepAura` (`366401`), moved `cur.PositionAt(dueMS)` inside the `stepAura` target loop, and checked `!IsBase && !IsRobo` alongside `NPCTemplateID == 0 && !IsNPC && !IsSummon && !IsMapObject` in `OnTargetDeath`, `stepAura`, and `Cast` slot 2.
  - Removed `b.SourceID == tgt.ID` restriction in `hold()` so all `nEffectType == 54` buffs on `tgt` are stripped regardless of source.
  - Passed `dir = 8` to `SetMotion` in `HandleFlight` and `cao_ready` and added local `caoEmitMoveScene` setting `Direction: 8` for `Interrupt`, `hold`, `HandleFlight`, and `cao_ready`.
  - Removed extra `cand.HasBuff(366801, nowMS)` check in `Cast` slot 2; added `cast.generation != cur.Generation` check in `cao_ready`; replaced `range map` in `syncCooldownSlots` with ordered `[]int{0, 1, 2, 10}`; improved `OnControl` / `OnDamage` / `release` parity.
- `server-go/internal/domain/tanks/caocao_parity_test.go`:
  - Fixed the inverted stealth assertion so E (`366201`) and R aura (`366401`) do NOT hit `358902` stealthed enemies (unless revealed by true sight) or stasis targets.
  - Added end-to-end regression tests using `arena.HandleInput` (`C503`/`C510`) + `ShiftAll` covering:
    - `OnDamage` + `OnSkillDamage` 3% heal and 15s cooldown shifted by `ShiftAll`.
    - `hold()` stripping ally-sourced `nEffectType == 54` CC-immunity buffs.
    - Hostage damage credit on enemy-on-hostage kill triggering R aura (`startAura`), while non-tank summon kills do not.
    - Space (`C503` slot 2) interrupt during 10ms `ready` (`S1583`) and during dash (`OnControl` stun/silence).
    - `Direction == 8` single `MoveEvent` parity on E pull and Space dash.
    - `CaoCaoHostageEnd` + `cao_hostage` / `cao_aura` `ShiftAll` pause/resume lifecycle.

---

## Shared-File Issues (Deferred)
1. **`server-go/internal/domain/tanks/kit_helpers.go:52-60` (`emitMoveScene`)**: Emits `MoveEvent` with `Direction: 0` instead of `8` (`combat_protocol.py:33` always encodes `Direction = 8`). Bypassed in `caocao.go` with local `caoEmitMoveScene`.
2. **`server-go/internal/domain/bots/profiles_ai01_20.go:1762-1766, 2959-2971`**: AI17 CaoCao (`10000091`) does not check `!actor.HasBuff(366401, nowMS)` (aura active) before choosing slot 10 (`bot_ai17.py:118, 211` checks `not actor.aura`).
3. **`server-go/internal/domain/arena/actor.go:3546-3549`**: `executeCast` breaks `510501` and `358902` on cast, but does not remove `30105` (`tank_actions.py:1912`).

---

## Known Python Bugs (ADR-0005)
1. `CaoCaoActions.on_damage` subtracts `0.3 * max_hp` from `passive_damage` on trigger (`self.passive_damage -= self.max_hp * D('.3')`), carrying over excess single-hit burst damage across the 15s cooldown window instead of resetting to `0`.
2. `CaoCaoActions.cast` applies `366301` (`反应A`, 10s) to the target during the 10ms `ready` windup and does not remove `366301` if `ready` or `dash` is interrupted before `_hold` completes (it is only cleaned up in `_release` or on 10s expiry).
3. `CaoCaoActions.redirect_damage` splits `half = amount / 2` and passes `resolved_damage=half, reflected=True` without checking whether `self.hostage` is still alive after `half` is dealt, though `on_target_death` handles immediate cleanup if `target` dies.

---

## Skill Description vs Python Discrepancies
1. **`366701` (`浴血枭雄` sub-skill) vs `366401` (`浴血枭雄` R)**: `BuffTemplate_table.xml` `366404` references `fEffectValA=366701`, whose `SkillTemplate_table.xml` `szDesc` says `120%` physical damage (`#PH_120%_IC#`), whereas `366401` `szDesc` says `50%` physical damage (`#PH_50%_IC#`) and Python `caocao_actions.py:234` deals `power * D('.5')` (`50%`).
2. **`366301` (`挟天子令诸侯`) hostage CC & collision implementation**: XML `Buff 366803`/`366807` have `fEffectValB=30` (leaving basic slot 0 unsealed in the mask) and `Buff 366802` has `iPersistTime=290` ("去除势不可挡"), while `366805` references `366501` (`特殊普攻`) and `366302` references `366601` (`碰撞`). Python instead blocks all actions (`blocked`/`skill_sealed` via `hostage`/`caocao_hostage`), strips all `nEffectType == 54` buffs immediately in `_hold`, and implements dash contact (`<= 72px`, vs `iSelectRange=36` radius) and 250ms ticks directly in `cao_dash` / `cao_hostage`.
3. **`366103` (`浴血枭雄` passive 3% heal)**: XML `szDesc` says "每次受到技能伤害时会恢复曹操3%的生命值", whereas Python `caocao_actions.py:69` requires `hit.hp_loss > 0` (fully shielded skill hits do not heal).
