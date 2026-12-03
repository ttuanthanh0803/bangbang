# Parity Review Report: `assassin` (`10000048` / `AssassinActions`)

- **Tank ID**: `10000048` (`key=tank_assassin`, `Sát thủ`)
- **Python Oracle**: `server/domain/actions/assassin_actions.py` (`AssassinActions`)
- **Go Implementation**: `server-go/internal/domain/tanks/assassin.go` (`AssassinBehavior`)
- **Go Tests**: `server-go/internal/domain/tanks/assassin_parity_test.go`
- **Cross-Package References Checked**:
  - `server/domain/battle/tank_actions.py` (`322214` 25% damage reduction, `322305` 50% damage reduction, `handle`, `remove_buff`, `_speed`, `damage`, `shoot`, `_flight`)
  - `server/domain/battle/battle_runtime.py` (`10000048` playable set, `_aquaman_absorbs`, `_water_blocked_flight`, `water_rects`)
  - `server/domain/battle/borrowed_e_rules.py` (`48: dict(update=borrowed_update, _visibility=assassin_visibility)`)
  - `server/domain/battle/kakashi_borrowing.py` (`322201` stealth break list)
  - `server/domain/bots/bot_ai09.py` / `bot_ai19.py` / `bot_teamwork.py`
  - `server-go/internal/domain/arena/actor.go`, `server-go/internal/domain/tanks/borrowed_e_rules.go`, `server-go/internal/domain/tanks/kakashi.go`

---

## 1. Function Parity Table

| Python (`assassin_actions.py`) | Go (`assassin.go`) | Status | Notes |
|---|---|---|---|
| `SLOTS` | `assassinSlots` | `match` | `{0: 322100, 1: 322201, 2: 322301, 10: 322401}` |
| `__init__` | `newAssassinBehavior` | `match` | `spaceCount=3`, `spaceNextCharge` inactive, `ready=nil`, `dash=nil`, `marks` ordered map |
| `_cooldown`, `_basic_slot`, `_space_slot` | `CooldownPacket`, `emitCD`, `syncSpaceSlot` | `match` | S1579 for `changed && ID==1`, S1572 otherwise; `322311` recast display when `322302` active; Space charge count & `spaceNextCharge` mirrored |
| `_stab_target` | `stabTarget` | `match` | Camp `(1,2)`, `!Alive`, `IsNPC\|\|IsSummon\|\|NPCTemplateID!=0`, `IsUntargetable`, buff `26` without `32`, `TeamVisible`, `0 < dist <= 300`; `cursorDist <= 72` priority then `(hp/max_hp, dist, id)` |
| `_isolated` | `isolated` | `match` | No other alive same-camp non-`IsMapObject` within `300.0` |
| `attr_bonus` | `AttrBonus` | `match` | Cancels XML `322101` `+0.25` on attr `1` (`-0.25`); skipped when `borrowed` |
| `_visibility` | `syncVisibility` | `match` | `UntargetableFlag = has26 && !has32`; no-op when `borrowed` (`borrowed_e_rules.assassin_visibility` always false since `322202` has type `32`) |
| `_speed` | `Speed` | `match` | If `322113 && 322203`, subtracts `pycompat.Round(iSpeed * 0.25)`, floored at `0` |
| `on_spawn` | `OnSpawn` | `match` | Skipped if `borrowed`; registers `&spaceNextCharge`, applies `322102, 322103`, syncs visibility, emits basic & space slots |
| `update` | `Update` | `match` | `borrowed`: only `SyncSpeed` & return. Normal: ends dash if `Motion==nil`, maintains `322101` isolation buff, syncs visibility, refills Space charges at `6000ms` (`slot=-1` CDR) |
| `remove_buff` | `RemoveBuff` | `match` | `322201` -> removes `322202..204`, applies `322211..214` (3000ms) if alive; `322302` -> emits Space slot; `322201\|202\|303` -> `syncVisibility` |
| `_reveal` | `reveal` | `match` | Removes `322201` and `322303` |
| `blocked` | `Blocked` | `match` | `ready != nil \|\| dash != nil` |
| `_end_dash` | `endDash` | `match` | Clips via `MoveDestination`, sets `Position`, clears `Motion` & `dash`, `ForcedUntil=now`, `StopMove`, removes `322311, 322312, 322341, 50353`, `SyncSpeed` |
| `interrupt` | `Interrupt` | `match` | Ends dash if active; clears `ready` & emits `EncodeInterrupt(322401)`; clears `UntargetableFlag` if dead |
| `on_target_death` | `OnTargetDeath` | `match` | Deletes victim from `marks` |
| `_deal` | `deal` | `match` | Applies `1.25` isolated mult if `mult==nil`, `Damage` with `CriticalHandled=critHandled, CriticalDisplay=critHandled`; on kill resets slot `1` & `10` to `0`, emits CDs, applies `322113` |
| `_mark` | `applyMark` | `match` | Checks `Alive` & `RejectBuff(EffectType:201)`; applies `322402..407, 322409`; snapshots `multiplier` & `322404` version; queues 3000ms detonation |
| `_own_mark` | `ownMark` | `match` | Checks `end > now`, `targetGen`, `HasBuff(322404)`, `BuffVersion(322404)==version` |
| `_basic_hit` | `basicHit` | `match` | `ratio=1.8` if stab else `1`; `amp` +0.25 if mark + `0.25*stacks(322322)` if stab; `*1.5` if crit; first mark hit heals `1.5*power` + `322422` + `322431` stun; stab applies `322322, 322323` & emits `SkillEvent(322321)` |
| `_flight` | `HandleFlight` | `match` | `CheckAbsorbed`, `ActorContact` sorted `(frac, id)`, static wall (`322100` only) + water wall (`WaterWallRects`), `ProjectileBlockedInArena`, `322100` single basicHit+BlownBullets, `322401` piercing `deal`+`applyMark` |
| `_start_dash` | `startDash` | `match` | Speed `720`, kind `4` (`roll`) or `3` (`track`), `ForcedUntil`, `50353`, `StopMove`, `MoveEvent`, 20ms step queue |
| `_dash_step` | `dashStep` | `match` | Stops on `Finished()`, stale gen/dash, `Motion==nil`; hits enemies on non-roll with `stab=true`, tracks target or transitions to `pierce` (+240px) with `322332, 322341` |
| `_event` (`assassin_warn`, `assassin_ready`, `assassin_mark_end`) | `scheduleWarn`, `Cast` (slot 10 closure), `applyMark` (closure) | `match` | `1000ms` warn loop (`305221` <=600px); `100ms` R windup (`ThroughWalls: true`); `3000ms` mark detonation (`0.2*missingHP` true dmg + `322412`) |
| `cast` | `Cast` | `match` | Guards (`Blocked`, `SkillSealed`, CD unless `recast`); slot 1 E stealth; slot 2 recast stab; `Inside && start!=dest`; slot 0 basic; slot 10 R windup; slot 2 roll |
| *(Go-only infra)* | `HandlesSlot0Cast`, `SetBorrowedMode`, `ShiftDeadlines` | `extra-in-go` | Required for `executeCast` slot-0 fallback prevention, Kakashi borrow mode, and `Arena.ShiftAll` |

---

## 2. Go-vs-Python Findings

No discrepancies found in `server-go/internal/domain/tanks/assassin.go`. All math (`apd.Decimal`, `pycompat.Round`), deterministic ordering (`ActorsInOrder`, `sort.SliceStable`, `pycompat.OrderedMap`), timer generation/version guards, `ShiftDeadlines` / `RegisterDeadline`, target filtering, buff/shield lifecycles, and borrowed-E isolation match `server/domain/actions/assassin_actions.py` and `borrowed_e_rules.py`.

---

## 3. Fixes Applied

No production code fixes needed in `server-go/internal/domain/tanks/assassin.go`.

Extended regression coverage in `server-go/internal/domain/tanks/assassin_parity_test.go` (`TestAssassinMultiStabStackingExpiryCleanseAndNonP1Packets`) to cover:
- Multi-stab `322322` stacking (`+25%` -> `+50%` cap) and `322321` `SkillEvent` emission
- `322302` natural expiry at `T+3000ms` emitting S1579 + S1572 reverting slot 2 to `322301`
- `stabTarget` edge rejections (exact overlap `dist == 0`, invisible `26` without `32`, wall LOS blocked) and `dest == start` acceptance during `recast`
- First marked hit triggered via Space stab (`322311`) + cleansed `322404` cancelling mark detonation
- E stealth natural expiry at `T+12000ms` triggering Frenzy (`322211..322214`) and stopping `305221` warn ticks, plus `322402` decaying slow (`-50%` -> `-45%` -> `-40%`)
- Non-player-1 (`ID != 1`) emitting `S1572` instead of `S1579` on changed slot updates

---

## 4. Shared-File Issues (Deferred to Phase 3)

1. **`server-go/internal/domain/arena/actor.go:3543` (`executeCast`)**:
   - `executeCast` unconditionally emits `t.Behavior.CooldownPacket(a, t, req.Slot, nowMS)` whenever `castEmitted` is true, including for `req.Slot == 0`.
   - In Python `server/domain/actions/assassin_actions.py:527-539`, `cast(0)` returns `packets + self.shoot(...)` without `self._cooldown(0)`, and `tank_actions.py:handle()` does not auto-emit `_cooldown()`.
   - Because `executeCast` is shared infrastructure across all tanks (and `assassin_parity_test.go:220` currently asserts `s1572Slot0 == 1` under this shared convention), no change was made to `actor.go` or `assassin.go`.

---

## 5. Known Python Bugs (ADR-0005)

1. **`_flight` does not check `target.is_untargetable()` (`assassin_actions.py:286-294`)**: Unlike `TankActions._flight` (`self.projectile_targetable`), `AssassinActions._flight` checks only `target.alive and target.camp != self.camp`. Ported faithfully in `assassin.go:462-469`.
2. **Stale `self.cooldowns[slot]` values after expiry (`assassin_actions.py:27-33`)**: `_cooldown` sends raw `self.cooldowns[slot]` without zeroing expired timestamps. Ported faithfully via `self.CooldownEnd(slot)`.

---

## 6. Skill Description vs Python Discrepancies

1. **`[322101]` `szDesc` isolation range (`360` vs `300`)**: `SkillTemplate 322101` `szDesc` states range `360`, whereas `SkillTemplate 322401` `szDesc` and `BuffTemplate 322101` (`fFixParam=300`) state `300`. Python `_isolated` uses `300`.
2. **`[322101]` `szDesc2` kill-reset scope & speed bonus**: `322101` `szDesc2` states "refreshes E skill; only killing players triggers this", and `322401` `szDesc` states "+100% move speed for 2s" while `322301` `szDesc2` states "+180% move speed for 2s". Python `_deal` refreshes **both** E (slot `1`) and R (slot `10`) on killing **any** enemy actor (including NPCs/summons/map objects), and applies `BuffTemplate 322113` (`fEffectValA=2`, i.e., **+200%** move speed for 2s, matching `322113`/`322201` Vietnamese descriptions).
3. **`[322201]` Frenzy duration (`322212`/`322213` `iPersistTime=5000` vs `3000`)**: XML `BuffTemplate 322212` & `322213` have `iPersistTime=5000`, whereas `322201` `szDesc` states 3 seconds and Python explicitly forces `duration=3000`.
4. **`[322301]` Roll stealth/shield/recast details**:
   - `BuffTemplate 322303` has `iPersistTime=750` in XML, whereas `szDesc2` says `0.5秒` and Python forces `duration=500`.
   - `BuffTemplate 322304` `szBuffDesc` says `1.5秒`, while `iPersistTime=1000` in XML and Python.
   - `BuffTemplate 322305` has `nTypeParam=20` (skill damage reduction), whereas `322301` `szDesc` and Python (`tank_actions.py:1061`, `actor.go:2269`) reduce **all** damage by `50%`.
   - `322301` `szDesc` says basic attack is replaced by sleeve-blade stab, whereas Python implements `322311` as a Space (slot `2`) recast (`322302` buff).
5. **`[322401]` Crossbow width & mark damage amp**:
   - `SkillTemplate 322401` has `iWidth=96` (`iSRangeParam=48`), whereas Python `_flight` uses standard `TANK_CONTACT_RADIUS = 36` (`actor_contact`).
   - `322401` `szDesc` states **all** damage against marked targets increases by `25%`, whereas `BuffTemplate 322406`/`322407` and Python `_basic_hit` apply the `+25%` amp only to basic hits (`322100` and `322321` stabs), not to `322401` R bolt or mark detonation true damage.
