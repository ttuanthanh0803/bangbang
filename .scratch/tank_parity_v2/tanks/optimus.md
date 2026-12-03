# Tank Logic Parity Report: `optimus` (`10000062`, `OptimusActions`)

- **Python oracle**: `server/domain/actions/optimus_actions.py`
- **Go implementation**: `server-go/internal/domain/tanks/optimus.go`
- **Go parity tests**: `server-go/internal/domain/tanks/optimus_parity_test.go`
- **Shared references checked**: `server/domain/battle/tank_actions.py`, `server/domain/battle/melee_common.py`, `server/domain/battle/battle_runtime.py`, `server/adapters/persistence/battle_persistence.py`, `server/domain/bots/bot_ai11.py`, `server-go/internal/domain/arena/actor.go`, `server-go/internal/domain/arena/packets.go`, `server-go/internal/domain/tanks/factory.go`, `server-go/internal/domain/modes/entry_snapshot.go`, `server-go/internal/domain/bots/profiles_ai01_20.go`.

---

## Function Parity Table

| Python (`optimus_actions.py`) | Go (`optimus.go`) | Status | Notes |
|---|---|---|---|
| `OptimusActions.__init__` | `NewOptimusBehavior` | `match` | Initializes `swing=819012`, `procLocks`. |
| `_cooldown` | `CooldownPacket`, `emitCD` | `diff` | `emitCD` skipped all calls when `a.ActiveCaster == self`, suppressing S1579 / slot-0 updates on melee slot 0 and Space slot 2. |
| `_resource` | `resource` | `diff` | Go checked `self.InStasis(nowMS)` instead of `self.NoelBoxID != 0` (blocking rage during `357402`/`DoraTravel`). |
| `attr_bonus` | `AttrBonus` | `match` | `0.5 * mp / 200` on attr `10` when `8190101` active. |
| `_speed` | `Speed` | `diff` | Go used `float64` instead of exact `Decimal` + `RoundHalfEven`. |
| `on_spawn` | `OnSpawn` | `match` | Resets `MP=0`, `form=nil`, `dash=nil`, `swing=819012`, `procLocks`, emits MP/CD0, applies `8190101..8190107`, queues 600ms rage tick. |
| `on_damage` | `OnDamage` | `match` | +5 rage when alive and `HPLoss > 0`. |
| `_hit` | `hit` | `diff` | `procLocks` stored unshifted `int64` instead of `arena.Deadline` shifted by `ShiftDeadlines`. |
| `on_bullet_hit` | `BaseBehavior.OnBulletHit` | `match` | No-op; flight hit logic runs in `HandleFlight`. |
| `_flight` | `HandleFlight` | `match` | Delegates `819010` to `piercingStep(..., pierce=false, ...)`. |
| `_end_form` | `endForm` | `match` | Clears `form`, sets 25s slot-2 CD, removes form/swing buffs, applies `8190321`, emits slot 0 & 2 CDs. |
| `interrupt` | `Interrupt` | `match` | Clears `dash`; calls `endForm` if `!self.Alive`. |
| `_sword_area` | `swordArea` | `match` | Applies `8190421` (self same gen), `8190422` (ally), `8190423` (enemy) for `min(550, end - now)`. |
| `_event('optimus_rage')` | `stepRage` | `match` | Checks `Alive && Generation == gen`, reschedules +600ms, calls `resource(-5)`. |
| `_event('optimus_sword_land')` | `Cast` slot 10 callback | `diff` | Used `tgt.IsUntargetable` instead of `!tgt.IsAreaTargetable`. |
| `_event('optimus_area')` | `stepSwordArea` | `match` | Refreshes `swordArea` every 500ms; removes sword and calls `RemoveObject` at `end`. |
| `_event('optimus_form_end')` | `Cast` slot 2 callback | `match` | Checks `t.form == form` pointer identity before calling `endForm`. |
| `_event('optimus_dash')` | `stepDash` | `match` | Uses `enemies(self)` (`IsUntargetable`), `ActorContact`, `8190222`, `1.96 * power`, 20ms step. |
| `cast` | `Cast`, `HandlesSlot0Cast` | `diff` | Slot 0 melee & slot 2 used `IsUntargetable` instead of `!IsAreaTargetable`; slot 1 `SetMotion` passed `dir=0` causing duplicate `MoveEvent`; `emitCD` suppressed slot-0 `1579`/`1572` updates. |
| *(Pause/resume support)* | `ShiftDeadlines` | `extra-in-go` | Required to shift unregistered `procLocks` deadlines during `Arena.ShiftAll`. |

---

## Go-vs-Python Findings

### High
1. **`emitCD` suppresses slot-0 `1579`/`1572` updates during `Cast` (`optimus.go:65-68`)**
   - Python `cast()` explicitly emits `self._cooldown(0, True)` (`S1579` when `self.id == 1`, `S1572` otherwise) when alternating melee swings in slot 0 (`819012 <-> 819013`) and when transforming in slot 2 (`819010 -> 819012`), in addition to the trailing `self._cooldown(slot)`.
   - Go `emitCD` returned early whenever `a.ActiveCaster == self`, suppressing both `S1579` on melee slot 0 and the slot-0 `819012` cooldown/skill-change packet on Space slot 2 (since `executeCast` only emits `CooldownPacket` for `req.Slot`).
2. **Three AoE loops use `IsUntargetable` instead of `!IsAreaTargetable` (`optimus.go:262, 325, 345`)**
   - Python `enemies(self, area=True)` in `optimus_actions.py:148, 218, 257` uses `a.is_area_targetable()`.
   - Go checked `tgt.IsUntargetable(...)` in slot 0 melee cone, slot 10 `optimus_sword_land`, and slot 2 Space burst, diverging for actors with `AreaWhileUntargetableProvider` (e.g. Doraemon flight) or custom `IsAreaTargetable`.
3. **`procLocks` uses raw `int64` without `ShiftDeadlines` (`optimus.go:37, 157, 171`)**
   - `procLocks` (`nowMS + 6000` per `(target.ID, target.Generation)`) was not shifted on `Arena.ShiftAll(deltaMS)`, allowing the 6s passive core-burst lock to expire prematurely across pause/resume.

### Medium
4. **Slot 1 dash emits a duplicate/spurious `MoveEvent` (`optimus.go:300, 308`)**
   - `self.SetMotion(a, start, chosen.pos, 960, 0, 3, nowMS)` with `dir=0` emits a `MoveEvent` at `start`, and `emitMoveScene` then emits a second `MoveEvent` at `Dest`. Python only emits one `MoveEvent` at `self.motion[1]` (`Dest`). Passing `dir=8` to `SetMotion` suppresses the extra start-coordinate `MoveEvent`.
5. **`resource()` checks `InStasis` instead of `NoelBoxID != 0` (`optimus.go:77`)**
   - Python `optimus_actions.py:33` checks `getattr(self, 'noel_box', None)` specifically, so Dr. Strange exile (`357402`) and Doraemon travel do not suppress rage changes.

### Low
6. **`Speed()` uses `float64` instead of `Decimal` + `RoundHalfEven`, and `hit()` does not clone `before := target.HP` (`optimus.go:106-108, 155`)**
   - Python computes `round(D(self.stats['iSpeed']) * D('.5') * self.mp / 200)` with `Decimal` and bankers rounding.

---

## Fixes Applied

1. Guarded `emitCD` with `if a.ActiveCaster == self && !changed && slot == a.CurrentSlot && a.DamageContextID != 0 { return }` and `max64(0, self.CooldownEnd(slot))`.
2. Switched AoE loops in slot 0 melee, slot 10 `optimus_sword_land`, and slot 2 Space burst from `tgt.IsUntargetable(...)` to `!tgt.IsAreaTargetable(...)`.
3. Converted `procLocks` to `map[arena.ActorGenKey]arena.Deadline` and implemented `ShiftDeadlines(deltaMS int64)` so `Arena.ShiftAll` shifts active 6s proc locks without double-shifting `a.Deadlines`-registered timers (`form`, `swords`, `dash`).
4. Changed slot 1 `SetMotion(..., 0, 3, nowMS)` to `SetMotion(..., 8, 3, nowMS)` so only the Python-matching destination `MoveEvent` is emitted.
5. Changed `resource()` stasis guard from `self.InStasis(nowMS)` to `self.NoelBoxID != 0`.
6. Computed `Speed()` bonus using `apd.Decimal` (`prec=60`) with `apd.RoundHalfEven` quantization, and cloned `target.HP` into `before` in `hit()`.

---

## Shared-File Issues (Deferred to Phase 3)

1. **`server-go/internal/domain/modes/entry_snapshot.go` vs `server/adapters/persistence/battle_persistence.py:570, 672`**:
   - On reconnect / initial entry snapshot (`present_packets`), Python emits an extra `actor._cooldown(0, True)` for `10000062` (to synchronize melee form skill ID `819012`/`819013` on slot 0) and emits `scene(mp=(struct.pack('<Ii', actor.id, math.ceil(actor.mp)),))` for `10000062`. Go `BuildEntrySnapshot` reads static `nBullet` (`819010`) into `MsgSBattleSelfData` and does not emit the extra slot-0 changed update or `SceneUpdate.MP` snapshot.
2. **`server-go/internal/domain/bots/profiles_ai01_20.go:2589-2603` vs `server/domain/bots/bot_ai11.py:175-181, 228-245`**:
   - Go bot AI11 for `10000062` checks `actor.DashID != 0` (which Optimus never sets), omits the `!actor.form` check on Space, omits `sword_endpoint` / `safe_endpoint` checks when casting E (`slot 1`), and omits `structure_choices` for `10000062`.

---

## Known Python Bugs (ADR-0005)

1. **`optimus_actions.py:240` (`_set_motion` without `allow_pass_water=True` / `through_walls`)**:
   - Python calls `self._set_motion(start, chosen['pos'], 960, now, 3)` with default wall/water clipping instead of obstacle-ignoring dash motion, despite XML skill `819021` stating "可以穿越障碍" (can pass through obstacles). Ported faithfully in Go (`self.SetMotion`).
2. **`optimus_actions.py:117` (`interrupt` only ends form when `not self.alive`)**:
   - `self.dash = None` runs on CC/displacement interrupt, while `_end_form` only runs on death (`not self.alive`). Ported faithfully.

---

## Skill Description vs Python Discrepancies

1. **Slot 1 (`819021`, 捍卫自由) slow percentage & duration**:
   - `SkillTemplate_table.xml` `szDesc` says "移动速度降低50%", whereas `BuffTemplate_table.xml` (`8190214`) has `szBuffDesc="移动速度降低35%，持续2秒"`, `iPersistTime="1500"`, `fEffectValA="-0.35"`. Python applies buff `8190214` (so `-35%` for `1500ms`).
2. **Slot 1 (`819021`, 捍卫自由) obstacle traversal**:
   - `SkillTemplate_table.xml` `szDesc` says "可以穿越障碍" (can pass through obstacles), whereas Python uses standard `_set_motion` (clipped by static walls and water walls).
3. **Slot 10 (`819041`, 审判之剑) duration**:
   - `SkillTemplate_table.xml` `szDesc` says "审判之剑存在3秒" (exists 3s), whereas Python schedules `optimus_sword_land` at `now + 500` and sets `cast['end'] = now + 2000` (500ms flight + 2000ms ground area = 2500ms total).
4. **Slot 2 (`819031`, 审判骑士) damage type header**:
   - `SkillTemplate_table.xml` `szDesc` header says `伤害类型：真实`, while the body specifies `#PH_337%_IC#的物理伤害` for the initial burst and `#PH_100%_IC#的真实伤害` for the melee basic attacks (`819012`/`819013`). Python matches the body (`physical` for Space burst, `true` for melee swings).
5. **Passive (`819011`, 核心爆裂 / `819041` passive)**:
   - `SkillTemplate_table.xml` (`819011`) says "额外造成敌人当前生命值10%的额外伤害" (unspecified type) and `819041` specifies `真实伤害` (true damage); Python deals `before * D('.1')` `'true'` damage with `basic=True` on first basic hit per `(target.id, target.generation)` every 6000ms.
