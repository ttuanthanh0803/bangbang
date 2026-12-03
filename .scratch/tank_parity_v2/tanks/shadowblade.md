# Tank Parity Review: Shadowblade (`10000108`)

- **Python Oracle**: `server/domain/actions/shadowblade_actions.py` (`ShadowbladeActions`)
- **Go Implementation**: `server-go/internal/domain/tanks/shadowblade.go` (`ShadowbladeBehavior`)
- **Go Parity Tests**: `server-go/internal/domain/tanks/shadowblade_parity_test.go`
- **XML References**: `TankBaseTemplate_table.xml` (`10000108`), `SkillTemplate_table.xml` (`383100`, `383101`, `383201`, `383211`, `383221`, `383301`, `383311`, `383401`, `383411`, `383421`, `383431`), `BuffTemplate_table.xml` (`383101..383461`), `EffectTemplate_table.xml` (`383100..383462`)

---

## Function Parity Table

| Python (`ShadowbladeActions`) | Go (`ShadowbladeBehavior`) | Status | Notes |
|---|---|---|---|
| `SLOTS`, `__init__` | `shadowbladeSlots`, `NewShadowbladeBehavior` | `match` | `eCount=2`, `links`, `assists`; `MP=100` set on `OnSpawn`. |
| *(none)* | `Init` | `extra-in-go` | Dead uncalled method; `OnSpawn` already calls `a.RegisterDeadline(&t.eNextCharge)`. |
| `_cooldown(slot, changed)` | `CooldownPacket`, `emitCD`, `syncECharge` | `diff` | **HIGH**: `emitCD` had `if a.ActiveCaster == self { return }`, which suppressed S1572 in `Update` (`arena.go:926` sets `ActiveCaster = actor`), suppressed `OnTargetDeath` CD reductions during `Cast`, and suppressed `S1579` on `RemoveBuff(383203)` in `Cast` slot 0. |
| `_resource(delta)` | `resource` (+ missing `AddResource`) | `diff` | Logic matches; missing `arena.ResourceProvider` (`AddResource`) for cross-kit energy restore (e.g. Athena shield). |
| `_factor()` | `factor` | `diff` | Missing borrowed-mode `_factor: one` override when Kakashi borrows E. |
| `_speed(now)` | `SpeedOverride`, `Speed` | `diff` | **MEDIUM**: `Speed` checked `if baseSpeed == 0 { return 0 }` (wrong if 100% slowed) and used `float64` `* 0.05` instead of `Decimal` bankers rounding (`round(iSpeed * D('.05') * (mp // 10))`). |
| `blocked(action, now)` | `Blocked` | `match` | Matches `ready != nil || dash != nil || BaseBehavior.Blocked(...)`. |
| `cc_immune(now, slow)` | `CCImmune` | `match` | `dash != nil || (ready != nil && ready.slot == 2)` + `TankActor.CCImmune` base checks. |
| `reject_buff(row, source, now)` | `RejectBuff` | `match` | Rejects enemy buffs during Space ready/dash (`dash != nil || (ready != nil && ready.slot == 2)`). |
| `block_hit(...)` | `BlockHit` | `match` | Absorbs `Basic` hits when `383402` or `383345` is active and restores HP by `amount`. |
| *(via `info['untargetable']`/`info['damage_immune']`)* | `IsUntargetable`, `DamageImmune` | `match` | Active during Space ready (`ready.slot == 2`) and Space dash (`dash != nil`). |
| `on_spawn(now)` | `OnSpawn` | `match` | Resets `MP=100`, `ready`, `dash`, `hitting`, `links`, `assists`; emits MP + slot 0 CD changed; applies `383101..383107`; queues 1000ms `shadow_energy`. |
| `remove_buff(template, now, expired)` | `RemoveBuff` | `diff` | Hook matches, but `emitCD(a, self, 0, true, nowMS)` was suppressed during `Cast` because `ActiveCaster == self`. |
| `update(now)` | `Update` | `diff` | **HIGH**: `emitCD` for E charge regen was suppressed because `arena.Step` sets `ActiveCaster = actor`; also `emitCD` was outside the charge loop instead of per tick, and `assists` lacked `ShiftDeadlines` + `generation` check. |
| `_deal(...)` | `deal` | `diff` | Missing `generation` stored in `assists`, `assists` uses raw `int64` instead of `arena.Deadline` + `ShiftDeadlines`, and missing borrowed-mode `shadow_deal` isolation (`SetBorrowedMode`). |
| `on_target_death(target, now)` | `OnTargetDeath` | `diff` | **HIGH**: `emitCD` for slots 2, 10, 1 was suppressed if death occurred during `Cast`; `assists` didn't verify `generation == self.Generation`; missing `t.borrowed` guard. |
| `_bounce_hit(flight, target, now)` | `bounceHit` | `diff` | **HIGH**: AoE filter used `en.IsUntargetable` instead of `!en.IsAreaTargetable` (`enemies(self, area=True)`). |
| `_flight(flight, now)` | `HandleFlight` | `match` | `383100` uses `piercingStep(..., pierce=false, 36.0)`; `383211`/`383221` homing retarget/contact/block/expire/20ms step match. |
| `_end_link(target, cast, now, pull)` | `endLink` | `match` | Cleans `links`, validates generation/source/version, strips `383403/383404/383405/383421/383431`, pulls 72px at 720px/s if `> 300` and queues `383461` slow. |
| `_link_step(cast, now)` | `stepLink` | `match` | 100ms checks for alive/gen/end/versions, `> 300` pull-snap, 1000ms `0.5*power` periodic energy ticks. |
| `_clear_form(now)` | `clearForm` | `match` | Clears `ready`/`dash`, removes `383302..383305, 383312..383314`, syncs speed. |
| `interrupt(now)` | `Interrupt` | `match` | Protected while alive in Space ready/dash; emits `S1583` on ready; clears form; ends all `links` without pull on death. |
| `on_control(source, template, now)` | `OnControl` | `match` | Interrupts E ready (`slot == 1`) on `nEffectType in (30, 35, 66)`. |
| `_field_hit(...)` | `fieldHit` | `match` | Deals energy damage, grants `383323` once per distinct `(id, gen)` damaged if alive & same gen. |
| `_field(cast, now)` | `stepField` | `diff` | **HIGH**: AoE filter used `tgt.IsUntargetable` instead of `!tgt.IsAreaTargetable`. |
| `_arrive(cast, now)` | inline in `Cast` Space dash | `diff` | **HIGH**: AoE filter used `tgt.IsUntargetable` instead of `!tgt.IsAreaTargetable`. **MEDIUM**: Dash used a single `dueMS+dur` timer instead of Python's 20ms `shadow_dash` polling loop (misses early arrival if water wall clips motion). |
| `_event(now, kind, data)` | `stepEnergy`, `stepLink`, `stepField`, `Cast` closures | `match` | All event callbacks carry generation/cast identity checks and register deadlines where needed. |
| `cast(slot, start, dest, target_id, now)` | `Cast` | `diff` | **HIGH**: Slot 10 AoE used `tgt.IsUntargetable` instead of `!tgt.IsAreaTargetable`; missing `SetBorrowedMode` isolation on slot 1 `eCount`/`eNextCharge`/`syncECharge`. |

---

## Go-vs-Python Findings

### High
1. **`emitCD` suppressed during `Update`, `OnTargetDeath` inside `Cast`, and `RemoveBuff(383203)` in slot 0 (`shadowblade.go:118-121`)**:
   `emitCD` returned early whenever `a.ActiveCaster == self`. However, `arena.go:926` sets `a.ActiveCaster = actor` with `a.CurrentSlot = -1` during `Arena.Step` (`Update`), and `actor.go:3510` sets `a.ActiveCaster = t` during `executeCast`. Consequently:
   - E charge regeneration in `Update` never emitted `S1572` cooldown updates.
   - Kill/assist cooldown reductions in `OnTargetDeath` during a `Cast` (e.g., R or basic kill) never emitted `S1572` for slots 2, 10, and 1.
   - Consuming `383203` in `Cast` slot 0 never emitted `S1579`/`S1572` from `RemoveBuff`.
2. **AoE loops used `IsUntargetable` instead of `!IsAreaTargetable` (`shadowblade.go:346, 582, 717, 737`)**:
   All four AoE loops (`bounceHit`, `stepField`, `_arrive`, `Cast` slot 10) correspond to `enemies(self, area=True)` in Python, which calls `is_area_targetable()`. Using `IsUntargetable` diverges for actors implementing `AreaWhileUntargetableProvider`.
3. **Missing `BorrowableBehavior` (`SetBorrowedMode`) isolation (`shadowblade.go`)**:
   Python `borrowed_e_rules.py:273` overrides `_deal: shadow_deal`, `_factor: one`, `on_target_death: nothing` for donor `10000108`. In Go, `ShadowbladeBehavior` did not implement `arena.BorrowableBehavior`, allowing Kakashi's borrowed E to scale with Kakashi's MP, overwrite Kakashi's slot 1 `Charges` via `syncECharge`, mutate `eCount`/`eNextCharge` on slot 1, and record `hitting`/`assists`.

### Medium
4. **Assist timestamps unshifted by `ShiftAll` and missing `generation` check (`shadowblade.go:47, 273, 295-298`)**:
   `t.assists` stored raw `int64` timestamps without `ShiftDeadlines(deltaMS int64)` and did not store Shadowblade's `generation` (`mark['generation'] == self.generation`). Pausing/resuming via `Arena.ShiftAll` would cause assist marks to expire early or persist improperly.
5. **Space dash arrival used single timer instead of 20ms `shadow_dash` loop (`shadowblade.go:696-727`)**:
   Python `shadow_dash` polls every `min(now + 20, self.motion[3])` and arrives as soon as `not self.motion or now >= self.motion[3]`. Go queued a single callback at `dueMS + dur`, which fails to arrive early if a water wall or displacement clips/clears `Motion`.
6. **`Speed` early zero-check and `float64` rounding (`shadowblade.go:162-168`)**:
   Python `ShadowbladeActions._speed` only returns `0` for `ready`, `dash`, root (`36`), stasis, or hold effects (`dracula_ritual`/`caocao_hostage`), NOT when `super()._speed` hits `0` from a 100% slow; and Python computes `round(int(iSpeed) * D('.05') * (mp // 10))` using `Decimal` bankers rounding rather than `float64 * 0.05`.

### Low
7. **Dead `Init` method and missing `AddResource` (`shadowblade.go:68-70`)**:
   `Init` has no caller in `arena` (`OnSpawn` already calls `a.RegisterDeadline(&t.eNextCharge)`). Implementing `arena.ResourceProvider` (`AddResource`) lets cross-kit resource grants (e.g., Athena shield) restore Shadowblade's energy.

---

## Fixes Applied

1. Removed `if a.ActiveCaster == self` guard from `emitCD`; added `t.borrowed` early return in `emitCD`/`syncECharge`, and skipped duplicate slot CD emission at the end of `Cast` only when `a.ActiveCaster == self && a.CurrentSlot == slot`. Moved `t.emitCD(a, self, 1, false, nowMS)` inside the `Update` charge loop.
2. Changed all four AoE loops (`bounceHit`, `stepField`, `_arrive`, `Cast` slot 10) from `IsUntargetable` to `!IsAreaTargetable`.
3. Implemented `arena.BorrowableBehavior` (`SetBorrowedMode(bool)`): when `t.borrowed` is true, `factor` returns `1`, `deal` omits `hitting`/`assists`, `OnTargetDeath` is a no-op, and `syncECharge`/`emitCD`/`eCount` updates are isolated from host cooldown slots.
4. Changed `assists` to `map[arena.ActorGenKey]*shadowAssist` with `end arena.Deadline` and `generation int`, and implemented `arena.DeadlineShifter` (`ShiftDeadlines`) to shift `assists` deadlines on `ShiftAll`.
5. Replaced the single `dueMS + dur` Space dash timer with a 20ms `stepDash` polling loop matching Python's `shadow_dash` (`if cur.Motion == nil || dMS >= cur.Motion.End.AtMS { arrive }`).
6. Updated `Speed` to check root/stasis/hold states explicitly instead of `if baseSpeed == 0`, and to compute the MP speed bonus using `apd.Decimal` with `apd.RoundHalfEven`.
7. Removed dead `Init` method and implemented `AddResource` (`arena.ResourceProvider`).
8. Expanded `server-go/internal/domain/tanks/shadowblade_parity_test.go` with comprehensive E2E tests covering `HandleInput`, energy decay, passive damage/speed scaling, E charge regen + S1572 emission, E empowered bounce + lifesteal + slow + interruption on stun/silence, Space ready/dash immunity + arrival + field ticks/silence/heal-reduction/shield + `ShiftAll`, R AoE + link periodic ticks + cleanse break + distance snap pull/slow + basic-attack absorb-to-HP shield, kill/assist resets, and Kakashi borrowed-E isolation.

---

## Shared-File Issues (Deferred to Phase 3)

- `server-go/internal/domain/arena/actor.go` (`FlightStep`, `ShootOptions`, `Damage`):
  - `FlightStep` does not propagate `flight['attack_key']` to `a.DamageContextID`, and `ShootOptions` has no `AttackKey` field. In Python (`battle_runtime.py:568-569`, `shadowblade_actions.py:194`), `383211` and chained `383221` bounces share `attack_key` for crystal crit caching and guild extra-shot deduplication (`EnhanceGuildExtraShots`).

---

## Known Python Bugs (ADR-0005)

- In `_bounce_hit` (`shadowblade_actions.py:167-168`), `if current: packets.extend(self._resource(10))` uses the pre-loop `current` snapshot rather than re-checking `self.alive` after the AoE loop (so if target #1's reflection kills Shadowblade, `_resource(10)` still executes). Go preserves this behavior.
- In `cast` slot 10 (`shadowblade_actions.py:555-556`), if an earlier R link remains in `self.links` and a new R hits no targets, `self._buff(383406, now)` is still re-applied. Go preserves this behavior.

---

## Skill Description vs Python Discrepancies (`xml_discrepancies`)

1. **`SkillTemplate [383101]` vs `[383401]` Kill Reward (25% vs 15%)**:
   `[383101]` `szDesc` states kills reduce all skill cooldowns by **25%** and restore **25%** HP and energy; `[383401]` `szDesc`, `EffectTemplate [383111..383113]`, and Python (`on_target_death`) use **15%** (`D('.15')`), and only reduce slots 2, 10, and E charge regen (not slot 0).
2. **`SkillTemplate [383401]` Passive Text ("能量穿透" vs Damage)**:
   `[383401]` `szDesc` says every 10 energy grants +5% move speed and +5% **energy penetration** ("能量穿透"); `[383101]` `szDesc` and Python grant +5% **damage** (`_factor`) and +5% **move speed** (`_speed`) per 10 energy, with no penetration bonus.
3. **`SkillTemplate [383211]` / `[383221]` & `BuffTemplate [383213]` Stale Descriptions/Names**:
   `[383211]` `szDesc` is generic basic bullet text ("普通炮弹，基础属性伤害"); `[383221]` `szDesc` is Pikachu chain-lightning text ("释放电球...155%的能量伤害...最多造成5次伤害"); `[383213]` `szBuffName` is "影·链" instead of "影·刃". Python implements `[383201]`'s 197% energy AoE + 75% decaying slow + 25% lifesteal + 10 energy per bounce, up to 3 bounces (`index < 4`).
4. **`BuffTemplate [383345]` & `[383402]` `szBuffDesc` ("技能伤害" vs Basic Attacks)**:
   Both `szBuffDesc` texts say they absorb **skill** damage ("受到技能伤害时吸收该伤害并转化为生命值"), whereas `SkillTemplate [383301]`/`[383401]` `szDesc` and Python `block_hit` absorb **basic attacks** (`basic=True`) and convert them to HP.
5. **`SkillTemplate [383411]`/`[383421]`/`[383431]` Shield Duration & `[383401]` Pull/szDesc2**:
   `[383411]`/`[383421]`/`[383431]` state `1.5s` shield duration, whereas `[383401]`, `BuffTemplate [383402]` (`iPersistTime=2000`), and Python use `2.0s`. `[383401]` `szDesc` describes pulling/slowing on cast, whereas Python only pulls & applies `383461` when the link snaps at distance `> 300`; `[383401]` `szDesc2` ("降低治疗和护盾效果") is stale unrelated text.
