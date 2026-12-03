# Tank Parity Review: chopper (`tank_chopper`, `10000029`, `ChopperActions`)

- **Python oracle**: `server/domain/actions/chopper_actions.py`
- **Go implementation**: `server-go/internal/domain/tanks/chopper.go`
- **Go test file**: `server-go/internal/domain/tanks/chopper_parity_test.go`
- **Cross-file references checked**:
  - `server/domain/battle/tank_actions.py` (`handle`, `shoot`, `_flight`, `damage`, `add_shield`, `restore_hp`, `skill_cooldown`, `fire_interval`, `buff_types`, `_speed`, `skill_sealed`, `on_shield_break`, `interrupt`, `on_death`, `_respawn`, `304302`, `304312`)
  - `server/domain/battle/battle_runtime.py` (`SUPPORTED_TANKS`, `_aquaman_absorbs`, `tick`)
  - `server/domain/battle/crystal_combat.py` (`cooldown`), `server/domain/battle/battle_levels.py` (`cooldown`)
  - `server/domain/battle/melee_common.py` (`prepare_displacement`)
  - `server/domain/bots/bot_ai01.py`, `bot_ai19.py`, `bot_teamwork.py`, `bot_setup.py`, `bot_elite.py`
  - `server-go/internal/domain/arena/actor.go`, `arena.go`, `crystal_combat.go`, `battle_levels.go`, `packets.go`
  - `data/bangbang.sqlite3` (`SkillTemplate_table`, `BuffTemplate_table`, `EffectTemplate_table`)

---

## Function Parity Table

| Python (`ChopperActions`) | Go (`ChopperBehavior`) | Status | Notes |
|---|---|---|---|
| `__init__` | `NewChopperBehavior` | `match` | Loads slots `{0: 304100, 1: 304201, 2: 304301, 10: 304401}`, `rCount = 2`, `rNextCharge` inactive, `shieldEpoch = 0`, `aura = nil`. |
| `_cooldown` | `CooldownPacket`, `emitCD` | `match` | Encodes `S1572` (`<IBbQQI`, 26 bytes) with `rCount` / `rNextCharge` on slot `10` and `-1` / `0` otherwise. |
| `on_spawn` | `OnSpawn` | `match` | Registers `rNextCharge`, syncs cooldown slots, increments `shieldEpoch`, adds buff-shield `304111` at `0.25 * MaxHP`. |
| `on_shield_break` + `_event('shield_return')` | `OnShieldBreak` + queued callback | `match` | Guards `shieldID == "304111" && self.Alive`, increments `shieldEpoch`, queues `OnSpawn` at `now + 15000` with `(generation, shieldEpoch)` guard, applies `304121`. |
| `interrupt` | `Interrupt` | `match` | Only clears `aura` and starts `SkillCooldown(25000, 2)` + emits `S1572` when `!self.Alive && t.aura != nil`; leaves mobile aura intact during non-lethal displacement/CC. Added `aura.end.Clear()` on cleanup. |
| `on_death` | `OnDeath` | `match` | Clears `aura` and increments `shieldEpoch`. Added `aura.end.Clear()` if active. |
| `update` | `Update` | `match` | Refills `rCount` up to `2` using `SkillCooldown(8000, -1)`, clears `rNextCharge` at `2`, syncs slot 10, emits `S1572`. |
| `_event('heal_aura')` | Queued closure in `Cast` (slot 2) | `match` | Re-checks `t.aura == aura && cur.Alive && cur.Generation == aura.generation`, heals `0.7 * aura.power` and applies `304312` to alive allies within `300`, ends aura and starts `SkillCooldown(25000, 2)` at `dueMS == aura.end.AtMS`. Added `aura.end.Clear()` at end. |
| `_flight` (304401) | `HandleFlight` | `diff` | `tgt.SetMotion(a, origin, dest, 480, 0, 3, nowMS)` passed `dir = 0` instead of `8`, emitting an extra spurious `MoveEvent` at `origin` before `emitMoveScene` at `dest`. |
| `cast` | `Cast` | `match` | Validates slot/block/seal/cooldown/`aura`/`rCount`/bounds/ally range `<= 480`, applies slot CDs (0: fire interval, 1: CDR 6000, 2: flat 6000, 10: CDR 4000 via `hasChargeSlot`), shoots energy basic/R wave, heals E `2.6 * power` + `304202`, starts Space aura (`304301..304304` + 12 ticks `500..6000`). |
| — | `HandlesSlot0Cast` | `extra-in-go` | Prevents `TankActor.executeCast` from falling back to physical shot when Chopper rejects slot 0 (`start == dest`, out of bounds). |
| — | `syncRSlot`, `syncCooldownSlots` | `extra-in-go` | Keeps `TankActor.Cooldowns` slot `10` charge metadata in sync for `SkillCooldown` and `CooldownPacket`. |

---

## Go-vs-Python Findings

### High / Medium

1. **[HIGH] Duplicate spurious `MoveEvent` on R wave (`304401`) knockback (`chopper.go:201`)**
   - **Python oracle** (`chopper_actions.py:135-137`): `target._set_motion(origin, dest, 480, now, kind=3)` sets motion state without emitting any scene packet; only `scene(moves=(self._move_event(dest, 480, 3, target.id),))` emits a single `MoveEvent` with `X=dest.X, Y=dest.Y, Speed=480, Direction=0, Kind=3`.
   - **Go code** (`chopper.go:201, 204`): Called `tgt.SetMotion(a, origin, dest, 480, 0, 3, nowMS)`. Because `dir == 0 != 8`, `TankActor.setMotionClipped` (`actor.go:645-655`) emitted a first `MoveEvent` at `origin`, and then `emitMoveScene` (`chopper.go:204`) emitted a second `MoveEvent` at `dest`.
   - **Fix**: Pass `dir = 8` to `tgt.SetMotion(a, origin, dest, 480, 8, 3, nowMS)` so only `emitMoveScene` emits the authoritative knockback `MoveEvent` at `dest`.

### Low

2. **[LOW] Registered `aura.end` deadlines not cleared on aura completion/interrupt/death (`chopper.go:138, 145, 310`)**
   - `aura.end` is registered in `a.Deadlines` on every Space cast. Clearing `aura.end.Clear()` when `aura` ends at `T+6000`, on `Interrupt`, and on `OnDeath` ensures `ShiftAll` does not unnecessarily shift expired `aura.end` deadlines.

---

## Fixes Applied

1. `server-go/internal/domain/tanks/chopper.go`:
   - Changed `tgt.SetMotion(a, origin, dest, 480, 0, 3, nowMS)` to `tgt.SetMotion(a, origin, dest, 480, 8, 3, nowMS)` in `HandleFlight` so R wave knockback emits only the single `MoveEvent` at `dest` matching Python.
   - Called `aura.end.Clear()` / `t.aura.end.Clear()` when clearing `t.aura` in `Interrupt`, `OnDeath`, and the final `heal_aura` tick.
2. `server-go/internal/domain/tanks/chopper_parity_test.go`:
   - Expanded parity tests via `arena.HandleInput` (`C510` / `C503`) to cover:
     - Spawn shield `304111` (25% MaxHP), shield break -> `304121` + 15s `shield_return` (with `ShiftAll`), and death/respawn epoch/generation cancellation of stale `shield_return`.
     - Rejected slot 0 (`C510` and `C503`) preserving stealth (`358902`) and cooldowns.
     - Valid slot 0 (`304100`) energy basic shot and hit.
     - Slot 1 (`304201`) E heal (`2.6 * iEgAtk`), `304202` decaying speed buff (`+50%` decaying `-5%` per 500ms), range limit (`>480` rejected), enemy target rejection, self-heal allowed, and CDR (`4800ms` with `-0.2` crystal).
     - Slot 2 (`304301`) Space aura: self buffs `304301..304304` (including Space silence `304304` and 50% damage reduction `304302`), 12 periodic ally heals (`0.7 * iEgAtk`) + `304312` (`25%` skill damage reduction) within 300px, non-lethal displacement NOT interrupting aura, post-6000ms cooldown (`25000 * 0.8 = 20000ms`), and death mid-aura calling `Interrupt` to put Space on CDR cooldown (`20000ms`).
     - Slot 10 (`304401`) R wave: 2 charges, `4000ms` lock (unaffected by CDR) vs `6400ms` charge refill (with `-0.2` crystal), single `MoveEvent` at knockback `dest` (no duplicate `MoveEvent` at `origin`), `304401` slow (`-40%`), energy damage (`2.26 * iEgAtk`), wall stop, and `ShiftAll` pause/resume shifting `rNextCharge`, `shield_return`, and `heal_aura`.

---

## Shared-File Issues (Deferred to Phase 3)

1. **`ProjectileAbsorber` vs `ProjectileBlockedInArena` for Zoro (`351401`) and Tsubasa (`386111`) in wide AoE waves**:
   - In Python, `Zoro`'s `351401` reflection lives inside `TankActions.projectile_blocked(target, now)` (checked per contacted target in `ChopperActions._flight` after `actor_contact(..., 98 + 36)`).
   - In Go, `ZoroBehavior` and `TsubasaBehavior` implement `arena.ProjectileAbsorber` (`AbsorbProjectile`) with a hardcoded `36.0` radius rather than `ProjectileBlockedInArena`, and `chopper.go:179` calls `a.CheckAbsorbed(...)` inside the target loop. Consequently, (a) a wave edge hitting Zoro/Tsubasa between `36px` and `134px` will not trigger their reflect, and (b) if Zoro/Tsubasa is within `36px` behind an earlier enemy in `ActorsInOrder()`, `a.CheckAbsorbed` on the earlier target can expire the wave before hitting that earlier target.
2. **`bots/profiles_ai01_20.go:1258` does not check `aura` before queueing slot 2**:
   - Python `bot_ai01.py:64` checks `if not actor.aura` before considering slot 2. Go `profiles_ai01_20.go:1258` appends slot 2 regardless (though `ChopperBehavior.Cast` rejects it and `TrySkills` falls through to slot 1).

---

## Known Python Bugs (ADR-0005)

None identified in `server/domain/actions/chopper_actions.py` itself. (Note: `ChopperActions._flight` omits the XML-described `+50%` bonus damage to minions; documented below as an XML-vs-Python discrepancy and faithfully preserved in Go.)

---

## Skill Description vs Python Discrepancies

1. **Passive `[304101]` `守护之盾` Shield Amount (`20%` vs `25%`)**:
   - `SkillTemplate_table.xml [304101]` `szDesc` states `"可抵挡20%生命值上限"`, whereas `SkillTemplate_table.xml [304401]` `szDesc` (`"可抵挡25%生命值上限的伤害"`), `BuffTemplate_table.xml [304111]` (`fFixParam=0.25`, `szBuffDesc="抵抗25%生命值上限"`), and Python `chopper_actions.py:35` (`self.max_hp * D('.25')`) all use **25% MaxHP**. Go faithfully matches Python (`0.25 * MaxHP`).
2. **R `[304401]` `鹿鹿波` Minion Bonus Damage (`+50%` in XML/EffectTable vs omitted in Python)**:
   - `SkillTemplate_table.xml [304401]` `szDesc` states `"对小兵造成额外50%的伤害"`, and `EffectTemplate_table.xml [304404]` has `fAddVal="3.39"` (`2.26 * 1.5`) with `nTargetFlag="129"`.
   - Python `chopper_actions.py:138` deals flat `flight['raw']` (`2.26 * iEgAtk`) to all targets with no `damage_bonus` or minion multiplier. Go faithfully matches Python.
3. **Unused Legacy Skill `[304311]` `恢复附近生命`**:
   - Exists in `SkillTemplate_table.xml` (`960%` heal over 6s, `+30%` self speed), whereas Chopper's actual slot 2 uses `[304301]` (`840%` heal over 6s = `12 * 0.7`, `+50%` self speed `304303`, `50%` self DR `304302`, `25%` ally skill DR `304312`).
