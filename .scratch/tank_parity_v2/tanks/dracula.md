# Tank Parity Report: `dracula` (`10000057`, `DraculaActions`)

- **Python Oracle**: `server/domain/actions/dracula_actions.py` (plus `server/domain/battle/tank_actions.py`, `server/domain/battle/melee_common.py`, `server/domain/bots/bot_ai.py`)
- **Go Implementation**: `server-go/internal/domain/tanks/dracula.go`
- **Go Tests**: `server-go/internal/domain/tanks/dracula_parity_test.go`

## 1. Function Parity Table

| Python Function | Go Function | Status | Notes |
|---|---|---|---|
| `SLOTS` | `draculaSlots` | match | `{0: 332100, 1: 332201, 2: 332301, 10: 332401}` |
| `__init__` | `newDraculaBehavior` | match | Initializes `dots` map and zero state |
| `_cooldown` | `emitCD`, `CooldownPacket` | diff | `Cast`/`endBat` emit duplicate `S1572` when `a.ActiveCaster == self && self.ID != 1` |
| `on_spawn` | `OnSpawn` | match | Registers `loanEnd`, clears state, emits slot 1 CD, applies `332101..332103` |
| `_speed` | `Speed` | match | Returns `0` while `d.ready != nil` |
| `blocked` | `Blocked` | match | Returns `true` while `d.ready != nil` |
| `_dot` | `applyDot` | match | Applies `332111` (target) + `332112` (self), refreshes/queues `regen` & `dot` |
| `_hit` | `hit` | match | `vampire = 1.25 - hp/max_hp` for non-basic while alive & same gen; triggers `applyDot` on `HPLoss > 0` |
| `_end_bat` | `endBat` | diff | Missing `tgt.IsAreaTargetable(a, nowMS)` filter; duplicate `S1572` on `Cast` cancel for `ID != 1` |
| `_loan` | `queueLink` (inline) | match | Bilateral 4-buff grant check and rollback via `endLink(..., true)` |
| `_end_link` | `endLink` | match | Sets slot 10 CD to `6000`, removes `332401`/`332402`, handles immediate vs 1.5s linger |
| `clear_loans` | `clearLoans` | diff | Fails to clear loans when `target == self` (Dracula cleansed) |
| `_unlock` | `unlock` | match | Clears `DraculaRitualActive`, removes `332311..332313`, syncs speed (shared `bool` limitation noted) |
| `interrupt` | `Interrupt` | diff | Wrongly calls `clearLoans` on death even when `d.link == nil` |
| `on_control` | `OnControl` | match | Interrupts `ready` on `EffectType in (35, 66)` when `mask == 0 || (mask & 4) != 0` |
| `on_target_death` | `OnTargetDeath` | match | Calls `clearLoans`, `endLink(true)`, `Interrupt` |
| `update` | `BaseBehavior.Update` | match | Delegates to base tick (`SyncSpeed`, crystal regen, guild passives) |
| `_flight` | `OnFlight` | diff | `actor.FlightStep` calls `OnFlight` *after* `Damage`, leaving `332211` without hit-time lifesteal on first tick / stale ratio on later ticks |
| `on_bullet_hit` | `OnBulletHit` | diff | Uses `d.lastHPLoss` which is stale when `Damage` returns early (e.g. `BlockHit`, `PreventLethalHit`, `416313`) |
| `damage` | `OnDamageDealt` | diff | `OnDamageDealt` skipped on early `Damage` returns |
| `_event('dracula_dot')` | `queueDot` | diff | Missing `DisableCrystalVamp: true` (`crystal_vamp=False` in Python) |
| `_event('dracula_regen')` | `queueRegen` | match | Heals `1%` MaxHP every 1000ms up to `end` |
| `_event('dracula_bat')` | `queueBat` | match | Targets nearest visible enemy within 360px `(dist, id)`, fires `332211` `0.66*power` physical homing |
| `_event('dracula_link')` | `queueLink` | match | 50ms check + 1000ms ticks up to 5000ms, checks buff versions/untargetable/distance > 360 |
| `_event('dracula_swap')` | `Cast` slot 2 callback | diff | Missing `tgt.DeathFloor` in `floor` calculation and trailing `cur.SyncSpeed(ar, dueMS)` |
| `cast` | `Cast` | diff | Slot 1 burst missing `tgt.IsAreaTargetable(a, nowMS)`; slot 1 `ID != 1` emits duplicate `S1572` |
| — | `StatLoanDelta`, `TargetStatLoanDelta` | diff | Does not check active loan buff (`332413..332416`) presence |

## 2. Go-vs-Python Findings

### High
1. **`queueDot` missing `DisableCrystalVamp: true`** (`dracula.go:216-219` vs `dracula_actions.py:252-259`):
   Python passes `crystal_vamp=False` to `self.damage` for `dracula_dot`. Go omits `DisableCrystalVamp: true`, allowing crystal spell vamp to trigger on DoT ticks.
2. **E (`332201`) initial & end bursts missing `IsAreaTargetable` check** (`dracula.go:275, 508` vs `dracula_actions.py:90, 470` + `melee_common.py:79-86`):
   Python uses `enemies(self, area=True)`, which requires `a.is_area_targetable()` (excluding stealthed `358902`, stasis, and untargetable actors). Go only checks `Alive` and `Camp`, hitting stealthed and untargetable targets. (Existing `dracula_parity_test.go:90-98` mistakenly asserted hitting stealthed `p2`.)
3. **Bat projectile (`332211`) hit-time lifesteal missed/stale due to `OnFlight` ordering** (`dracula.go:425-433, 660-667` vs `dracula_actions.py:214-223`):
   Python `_flight` sets `flight['lifesteal']` from current `self.hp / self.max_hp` *before* `super()._flight()` resolves `Damage`. In Go `actor.go:3280`, `OnFlight` runs *after* `Damage`, so `332211` hits on tick 1 get `nil` lifesteal and later ticks get a stale value. Implementing `arena.LifestealProvider` (`DamageLifesteal`) for `opts.SkillID == 332211` fixes this at hit time without affecting `dracula_swap` (`SkillID == 0`, pre-swap `vamp`) or `332100` (`basic`).

### Medium
4. **`OnBulletHit` uses potentially stale `d.lastHPLoss`** (`dracula.go:435-439` vs `dracula_actions.py:225-238`):
   When `Damage` returns early (`BlockHit`, `MapShieldHits`, `PreventLethalHit`, `416313`), `OnDamageDealt` is not invoked, leaving `d.lastHPLoss` from a prior hit. `OnBulletHit` already receives `out arena.HitOutcome` for the current bullet and should inspect `out` directly.
5. **`StatLoanDelta` / `TargetStatLoanDelta` do not verify loan buffs `332413..332416`** (`dracula.go:116-148` vs `tank_actions.py:258-268`):
   Python `combat_stat` requires `self.has_buff(attack_buff/armor_buff, now)`. Storing `self *arena.TankActor` in `OnSpawn` lets `StatLoanDelta` check `332413`/`332415` (and `self.Alive`) and `TargetStatLoanDelta` check `332414`/`332416`.
6. **`clearLoans` skips cleanup when `target` is Dracula (`self`)** (`dracula.go:348-365` vs `dracula_actions.py:157-166` + `tank_actions.py:334-337`):
   Cleansing Dracula during the 1.5s linger calls `OnTargetCleanse(a, self, self, nowMS)`, which currently returns early because `target.ID != d.loanTargetID`.
7. **`Interrupt` clears lingering victim loans on Dracula's death** (`dracula.go:391-395` vs `dracula_actions.py:189-190`):
   Python `interrupt` only calls `_end_link(now, True)` when `!self.alive`; if the link already broke (`self.link is None`) and is lingering for 1.5s, victim keeps `332414`/`332416` until expiry.
8. **`dracula_swap` missing `tgt.DeathFloor` and trailing `SyncSpeed`** (`dracula.go:596-602, 628` vs `dracula_actions.py:380-386, 402`):
   Python clamps `floor` using `max(death_floor, 1 if has_buff(359301) else 0)` and calls `sync_speed(now)` at the end.

### Low
9. **Duplicate `S1572` cooldown emission for `slot == 1` when `self.ID != 1`** (`dracula.go:282, 631-633`):
   When `a.ActiveCaster == self && self.ID != 1`, `executeCast` emits `CooldownPacket` (`S1572`), so calling `d.emitCD(a, self, 1, true)` inside `Cast`/`endBat` duplicates `S1572`. Guarding with `a.ActiveCaster != self || self.ID == 1` avoids the duplicate while keeping `S1579` for `ID == 1`.

## 3. Fixes Applied
- `server-go/internal/domain/tanks/dracula.go`:
  - Added `DisableCrystalVamp: true` to `queueDot` (`332111` DoT ticks), matching `crystal_vamp=False` in Python.
  - Added `!tgt.IsAreaTargetable(a, nowMS)` filtering to E (`332201`) initial burst (`Cast` slot 1) and exit burst (`endBat`), matching Python `enemies(self, area=True)`.
  - Implemented `arena.LifestealProvider` (`DamageLifesteal`) for `opts.SkillID == 332211 && !opts.Reflected` and removed stale `OnFlight` mutation, ensuring bat swarm projectiles evaluate Dracula's missing-HP vamp at hit time even on their first 20ms flight tick.
  - Updated `OnBulletHit` to read `out.Applied && out.Result.HPLoss != nil && out.Result.HPLoss.Sign() > 0` directly from `out` instead of `d.lastHPLoss` (and removed unused `lastHPLoss` / `OnDamageDealt`).
  - Stored `self` in `OnSpawn` and updated `StatLoanDelta` / `TargetStatLoanDelta` to verify `332413`/`332415` on Dracula (plus `self.Alive`) and `332414`/`332416` on target.
  - Updated `clearLoans` to also handle `target.ID == self.ID` (cleansing Dracula) and check `BuffSource == self.ID` before removing `332413..332416`.
  - Removed unconditional `d.clearLoans(a, self, nil, nowMS)` from `Interrupt` on death so lingering post-break victim debuffs persist until expiry matching Python.
  - Added `tgt.DeathFloor` handling and trailing `cur.SyncSpeed(ar, dueMS)` to Space (`332301`) `dracula_swap` resolution.
  - Guarded slot-1 `emitCD` in `Cast` and `endBat` with `a.ActiveCaster != self || self.ID == 1` to avoid duplicate `S1572` for `self.ID != 1`.
- `server-go/internal/domain/tanks/dracula_parity_test.go`:
  - Corrected stealth assertion in `TestDraculaSlot0RejectBatStealthHitLinkLoansAndSpaceSwap` (stealthed `p2` skipped by E initial burst; visible `p2` hit on E cancel after 500ms lock).
  - Added `TestDraculaBatFirstTickHitTimeLifestealAndDotNoCrystalVamp`, `TestDraculaLinkLoansCleanseDeathAndShiftAll`, and `TestDraculaSpaceSwapDeathFloorAndSilenceInterrupt`.

## 4. Shared-File Issues (Deferred)
- `server-go/internal/domain/arena/actor.go`: `TankActor.DraculaRitualActive` is a `bool` rather than a cast identity (`actor.dracula_ritual is cast` in Python), so concurrent mirror-match Dracula Space rituals on the same target cannot distinguish which cast owns the lock.
- `server-go/internal/domain/arena/actor.go:3280`: `FlightStep` calls `Behavior.OnFlight` after `Damage` rather than before (unlike Python `TankActions._flight`). Worked around for Dracula via `LifestealProvider`.
- `server-go/internal/domain/arena/actor.go:3543`: `executeCast` always emits `CooldownPacket` (`S1572`) on `Cast` returning true with output, whereas Python emits only `S1579` (not `S1572`) when `changed=True and self.id == 1` for slot 1 bat form.

## 5. Known Python Bugs (ADR-0005)
- `DraculaActions.cast` sets initial slot 10 (R) cooldown using `5000` ms (`now + skill_cooldown(5000, 10)`) and resets it to `6000` ms in `_end_link`, whereas XML `332401` states the skill only enters cooldown after completion. Ported faithfully to Go.
- `DraculaActions._loan` and `_end_link` use `target.combat_stat('iAttack'/'iArmor', now) * D('.1')` and do not steal `iEgAtk`/`iEgArmor` despite XML saying "攻击和防御". Ported faithfully to Go.

## 6. Skill Description vs Python Discrepancies
1. **332211 (蝙蝠群 / 释放)**: XML `332211` states `召唤10个幽灵...造成129%的能量伤害` (energy). Python fires up to 6 homing projectiles (one every 500ms over 3s) dealing `66%` physical (`school='physical'`) damage (matching XML `332201` text).
2. **332201 (黑翼蝙蝠) burst radius**: XML omits the AoE radius; Python uses `<= 120` px for both initial and exit bursts.
3. **332221 (取消蝙蝠形态)**: XML has no cooldown/delay; Python enforces a `500` ms lock (`begin + 500` and buff `332209`).
4. **332101 vs 332401 passive**: XML `332101` says basic attack only (`普攻命中敌人后`), while `332401` says basic and skills (`普攻和技能命中敌人后`). Python triggers `_dot` on both basic and skill HP loss.
5. **332401 (血色契约) linger & cooldown**: XML `332401` states `断裂后的1.5秒内德古拉和敌方目标仍会受到契约连线的影响` and `释放完后才进入冷却`; Python lingers only the stat loans (`332413..332416`) for 1.5s on non-immediate breaks (not HP drain ticks) and sets a `5000` ms placeholder cooldown on cast before `6000` ms on `_end_link`. Buff `332401` XML desc says `3秒` while `iPersistTime=5000`.
6. **332301 (鲜血仪式) windup time**: XML `iReadyTime=1000`, while `szDesc` says `1.5秒` and buff `332311` has `iPersistTime=1500`. Python uses `1500` ms.
