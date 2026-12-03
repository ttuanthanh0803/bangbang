# Tank Parity Report: `ironman` (`10000001` / `IronManActions`)

- **Python oracle:** `server/domain/actions/ironman_actions.py` (cross-checked with `server/domain/battle/tank_actions.py`, `server/domain/battle/melee_common.py`, `server/domain/battle/combat_protocol.py`, `server/domain/bots/bot_ai.py`)
- **Go implementation:** `server-go/internal/domain/tanks/ironman.go`
- **Go tests:** `server-go/internal/domain/tanks/ironman_parity_test.go`
- **XML reference:** `TankBaseTemplate_table.xml` (`10000001`), `SkillTemplate_table.xml` (`363100`, `363101`, `363201`, `363301`, `363401`, `363501`, `363601`), `BuffTemplate_table.xml` (`363101..363602`)

---

## 1. Function Parity Table

| Python (`ironman_actions.py`) | Go (`ironman.go`) | Status | Notes |
|---|---|---|---|
| `SLOTS`, `CHANNEL_BUFFS` | `ironManSlots`, `ironManSlotOrder`, `ironManChannelBuffs` | `match` | Slots `{0:363100, 1:363201, 2:363301, 10:363401}`; channel buffs `(363301, 363303, 363304, 363302, 363308, 363309)` |
| `__init__` | `newIronManBehavior` | `match` | Loads skill rows and `BuffTemplate` `363301` (`fEffectValB` rotation speed) |
| `_cooldown(slot, changed)` | `emitCD`, `CooldownPacket` | `match` | Slot 2 overrides skill to `363601` and `end=0` while `cancelAvailable`; `ID==1 && changed` emits `S1579`, else `S1572` |
| `on_spawn(now)` | `OnSpawn` | `match` | Increments `shieldEpoch`, syncs cooldown slots, grants permanent `363102` shield (`0.3 * MaxHP`) |
| `blocked(action, now)` | `Blocked` | `match` | Blocks when `ready != nil \|\| channel != nil` (combined with `TankActor.Blocked`) |
| `_speed(now)` | `SpeedOverride` | `match` | Returns `0, true` while `channel != nil` |
| `on_shield_break(template, now)` | `OnShieldBreak` | `match` | Guards `template == 363102`; increments `shieldEpoch`, applies `363104` (+ `363103` and 15000ms `shield_return` if `Alive`), deals `2.36 * iAttack` physical AoE `<= 300px` |
| `interrupt(now)` | `Interrupt`, `interrupt` | `match` | Emits `S1583` for pending `ready`; clears `channel` & `cancelAvailable`, removes `CHANNEL_BUFFS + 363601`, emits `S1579/S1572` + `S1572` |
| `on_death()` | `OnDeath` | `match` | Clears `ready`, `channel`, `cancelAvailable`, increments `shieldEpoch` |
| `on_bullet_hit(flight, target, now)` | `OnBulletHit` | `match` | Guards `363401`; applies `363203` if `target.HasBuff(363206)`, then applies `363402` and `363403` |
| `handle(514, payload)` | `HandleInput` | `match` | Exact `len(payload) == 8`, `channel != nil`, `Alive`, `SceneID == a.SceneID`, `pt != cur` updates `channel.dest` |
| `bot_beam_dest(now)` | `botBeamDest` | `match` | Uniform rotator (`fEffectValB` deg/s = 30), 2000px projection rounded via `pycompat.Round` |
| `aim_bot_channel(dest, now)` | `AimBotChannel` | `match` | Updates `beamGoal` and emits `S1603` |
| `_area_object` | `a.AddObject` | `match` | Allocates `ObjectTypeMapObject` and emits `S1556` |
| `_event` (`shield_return`, `prepared`, `area_start`, `area_end`, `area_tick`, `beam_tick`, `enable_cancel`, `channel_end`) | inline closures in `OnShieldBreak`, `Cast`, `onPrepared` | `match` | Event heap ordering at `dueMS+4000` (`unbuff` -> `beam_tick` -> `channel_end`), multipliers, lifesteal, strip capsule (`maxLen=600, halfWidth=24, radius=36`) match Python |
| `cast(slot, start, dest, target, now)` | `Cast` | `match` | Cancel path checked before `Blocked`; range/inside/start!=dest guards; slot 0 `Shoot`; `PrepareDisplacement` + `ready` + `iReadyTime`; `Moves` + `Skills(Ready:1)` + CD |
| *(Go capability)* | `HandlesSlot0Cast` | `extra-in-go` | Prevents `executeCast` default slot-0 fallback |
| *(Go capability)* | `IsReady` | `extra-in-go` | Reports `im.ready != nil` to `TankActor.IsChannelingOrReady()` |
| *(Go capability)* | `ShiftDeadlines` | `extra-in-go` | Shifts `im.channel.began` and `im.channel.beamAim` during `Arena.ShiftAll` |
| *(missing Go capability)* | `IsChanneling` | `missing-in-go` | **High**: `IronManBehavior` omitted `IsChanneling() bool { return im.channel != nil }`, so `TankActor.IsChannelingOrReady()`, `bots.GuildBusy`, `bots.aiActorBusy`, and `bots.HoldSuppressedWithBrain` treated a channeling IronMan as non-channeling |

---

## 2. Go-vs-Python Findings

### High
1. **`IronManBehavior` missing `IsChanneling() bool` (`server-go/internal/domain/tanks/ironman.go`)**
   - `IronManBehavior` implemented `IsReady() bool { return im.ready != nil }`, but did NOT implement `IsChanneling() bool { return im.channel != nil }`.
   - Callers in `arena/actor.go:211-220` (`TankActor.IsChannelingOrReady()`), `bots/controller.go:1232, 1917, 2102, 2236`, `bots/execution.go:37` (`HoldSuppressedWithBrain`), `bots/guild_ai.go:51` (`GuildBusy`), and `bots/profiles_ai01_20.go:288` (`aiActorBusy`) inspect `IsChanneling()` / `IsChannelingOrReady()` to detect whether an actor is mid-channel.
   - Without `IsChanneling()`, during the 4000ms Space beam (`im.ready == nil`, `im.channel != nil`), `IsChannelingOrReady()`, `GuildBusy()`, and `aiActorBusy()` all returned `false`, allowing bot AI / guild AI to treat a channeling IronMan as idle (e.g. attempting guild skills or failing channel suppression checks).
   - Note: `actor.go:1511` (`ApplyBuff` `silenceChuChannel`) also checks `t.TankID == 10000112`, so implementing `IsChanneling()` on `IronManBehavior` has no unintended side effect there.

### Medium / Low
- None found in `ironman.go`. All arithmetic (`apd.Decimal`), rounding (`pycompat.Round`), iteration order (`ActorsInOrder()`), packet sizes/layouts (`S1564` 22B `SkillEvent`, `S1572` 26B, `S1579` 22B, `S1583` 8B, `S1603` 8B, `S1556` 35B), `ShiftDeadlines`, `OnDeath`/`Interrupt`/`OnSpawn`, and `C503` cancel wiring match `ironman_actions.py`.

---

## 3. Fixes Applied

1. Added `IsChanneling() bool { return im.channel != nil }` on `IronManBehavior` in `server-go/internal/domain/tanks/ironman.go`.
2. Expanded `server-go/internal/domain/tanks/ironman_parity_test.go` with regression coverage for:
   - `IsChanneling()` and `IsChannelingOrReady()` across ready windup (`+0..50ms`), active Space channel (`+50..4050ms`), manual C503 cancel, and death/natural end.
   - Death during Space channel + respawn lifecycle (`OnDeath` clearing channel/ready/epoch, invalidating stale `shield_return` from prior life, and `OnSpawn` restoring permanent `363102` shield on respawn).
   - Non-human bot Space beam rotation (`AimBotChannel` + `ShiftAll` shifting `beamAim` / `began` deadlines).

---

## 4. Shared-File Issues (Deferred to Phase 3)

- None observed for `ironman`. (`AddBuffShield` in `arena/actor.go:1819-1834` relies on `a.Catalog != nil` to read `iPersistTime=-1` for `363102`; all standard arena setups supply `Catalog`, and `TeamSpaceCooldowns`/`ImmediatePositions` and `MsgCBattleSkill` `ExecuteCast` wiring are already in place.)

---

## 5. Known Python Bugs (ADR-0005)

- None identified in `server/domain/actions/ironman_actions.py` itself beyond intentional V1/XML divergences documented in Section 6 below.

---

## 6. Skill Description vs Python Discrepancies

1. **Building damage exclusion / reduction (`对建筑不造成伤害` / `对建筑造成的伤害降低50%`)**:
   - XML `363101` (passive explosion), `363401` (R projectile), and `363301` (Space beam) state `对建筑不造成伤害` ("does not deal damage to buildings"), and `363201` (E barrage) states `对建筑造成的伤害降低50%` ("damage dealt to buildings reduced by 50%").
   - Python `ironman_actions.py` does not filter out `map_object` targets in `on_shield_break`, `beam_tick`, or `shoot(363401)`, nor does `area_tick` apply a 50% building-specific multiplier (relying only on generic `MapObject.skill_damage_multiplier`). Go faithfully mirrors Python.
2. **R projectile (`363401`) AoE explosion vs single-target hit**:
   - XML `363401` (`iWidth=96`, `iSRangeParam=96`) describes exploding on the first enemy hit to damage all surrounding enemies (`触碰到第一个敌人时立即爆炸，对周围所有敌人造成...伤害`).
   - Python `ironman_actions.py:172` uses standard `self.shoot(363401, ...)` single-target contact (`TANK_CONTACT_RADIUS = 36`) without AoE splash on hit. Go faithfully mirrors Python.
3. **Passive (`363101`) active description vs R (`363401`)**:
   - XML `363101` (`nSkill3`) describes both passive shield and a `242%` active particle cannon without slow, while `363401` (`nSkill4`) has `267%` + decaying 75% slow (`363403`). Python only maps `SLOTS[10] = 363401` (`363101` is not castable). Go faithfully mirrors Python.
4. **Space cancel buff (`363305`, `363601`, `363602`)**:
   - XML `BuffTemplate_table.xml` defines helper timer/swap buffs `363305`, `363601`, `363602`. Python implements the 1s unlock directly via `_queue(now + 1000, 'enable_cancel', cast)` + `cancel_available` + `_cooldown(2, ...)` (only calling `remove_buff(363601)` defensively on `interrupt`). Go faithfully mirrors Python.
