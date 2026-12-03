# Tank Parity Review — Doctor Strange (`10000083` / `strange`)

- **Python Oracle**: `server/domain/actions/strange_actions.py` (`StrangeActions`, `StrangeShadow`)
- **Go Implementation**: `server-go/internal/domain/tanks/strange.go` (`StrangeBehavior`, `strangeShadowBehavior`)
- **Go Tests**: `server-go/internal/domain/tanks/strange_parity_test.go`

---

## Function Parity Table

| Python Symbol | Go Symbol | Status | Notes |
|---|---|---|---|
| `SLOTS` | `strangeSlots` | match | `{0: 357100, 1: 357201, 2: 357301, 10: 357401}` |
| `StrangeActions.__init__` | `NewStrangeBehavior` | match | Initializes `shieldPower=0`, `rMarks` |
| `StrangeActions._cooldown` | `CooldownPacket` / `emitCD` | diff | `Cast` called `emitCD` AND `executeCast` emitted `CooldownPacket` (duplicate S1572); `emitCD` also lacked `t.borrowed` guard |
| `StrangeActions.on_spawn` | `OnSpawn` | match | Resets state, emits slot 0/1 changed CD, applies `357101`, `357102`, `357103` |
| `StrangeActions.reject_buff` | `RejectBuff` | match | Rejects enemy `nEffectType` `35` or `66` (allows self `357207`) |
| `StrangeActions.blocked` | `Blocked` | match | Blocked while `ready != nil` |
| `StrangeActions._speed` | `SpeedOverride` | match | Returns `0, true` while `ready != nil` |
| `StrangeActions.interrupt` | `Interrupt` | diff | `clone.CommitHP` passed `self` instead of `clone` as `src` (S1605 creditID diff) |
| `StrangeActions.on_target_death` | `OnTargetDeath` | match | Clears `rMarks`; if shadow dies, clears `shadow`, removes `357205`, emits slot 1 changed CD |
| `StrangeActions._area` | `areaEnemyTargets` loops | match | Area-targetable enemies within radius, breaks on `Finished()` |
| `StrangeActions._reveal` / `strange_reveal` | `revealPulse` / `stepReveal` | diff | `revealPulse` lacked `t.borrowed` suppression for Kakashi borrowed E |
| `StrangeActions._grant_shield` | `grantShield` | diff | `grantShield` lacked `t.borrowed` suppression for Kakashi borrowed E |
| `StrangeActions.remove_buff` | `RemoveBuff` | diff | Lacked `t.borrowed` guard on `357111` burst; otherwise matches `357111` true damage + `357132` stacking slow + `357133` + `357406` CD refresh |
| `StrangeActions._skill_hit` | `skillHit` | diff | Hardcoded `SkillID: 357201` for all skill calls instead of passing caller's skill ID |
| `StrangeActions._r_hit` / `strange_exile_end` | `HandleFlight` (`357401`) | match | Deals 144% energy dmg, applies `357402` exile + `357405` obj, grants `357406` + slot 0 CD, schedules `357403` (2s) + `357404` (`end-now`) |
| `StrangeActions._flight` / `_empowered_hit` | `HandleFlight` (`357411`) | match | `piercingStep` (`pierce=false`), 2x dmg + `1.5 * power` heal + consumes `357404` & `rMarks` |
| `StrangeActions._event` (`strange_cast`, `strange_pulse`, `strange_field_open`, `strange_field`) | `Cast` closures / `stepField` | diff | E2 `clone.CommitHP` passed `cur` instead of `clone`; E1 `SpawnSummon` missing `Name` & `NPCTemplateID`, `357221` caster was `cur` instead of `clone`, `emitCD` lacked `t.borrowed` guard |
| `StrangeActions.cast` | `Cast` | diff | `emitCD(..., false)` caused duplicate S1572 when invoked via `executeCast` |
| `StrangeShadow.__init__` / `snapshot` / `sync_speed` / `commit_hp` / `_event` / `_respawn` | `strangeShadowBehavior` | diff | Missing `NPCTemplateID = 357201`, `Name`, and `cloneDecimal(s.hp)` |

---

## Go-vs-Python Findings

### High
1. **Missing `BorrowableBehavior` (`SetBorrowedMode`) isolation for Kakashi borrowed E (`10000083`)**:
   - `server/domain/battle/borrowed_e_rules.py:253` and `server-go/internal/domain/tanks/borrowed_e_rules.go:65` mark `_grant_shield` and `_reveal` as disabled passives for donor `10000083`.
   - `StrangeBehavior` did not implement `SetBorrowedMode(bool)`, so when Kakashi borrowed Strange's E, E1/pulse hits granted Kakashi Strange's passive 10% MaxHP shield (`357111`) + shield-break explosion (`25%` true dmg + slow) and passive reveal (`357121`/`357141`), and `emitCD` directly emitted Strange's `357201`/`357211` cooldown packets instead of letting `KakashiBehavior` handle slot 1 CD updates (while `CooldownPacket` must still return `357201`/`357211` so `KakashiBehavior.slotCooldownSpec` and `borrowFinished` can read recast state).

### Medium
2. **Duplicate `S1572` Cooldown packet on Cast**:
   - `StrangeBehavior.Cast` calls `t.emitCD(a, self, slot, false, nowMS)` on slots `0, 10, 2, 1`, and `TankActor.executeCast` (`actor.go:3543`) also emits `t.Behavior.CooldownPacket(a, t, req.Slot, nowMS)`, emitting two `S1572` packets per cast.
3. **`StrangeShadow` missing `NPCTemplateID = 357201` (and `Name`, `HP` clone)**:
   - Python sets `npc_template=357201` and `name=self.info['name']` on `StrangeShadow`. Without `NPCTemplateID = 357201`, `TankActor.Cleanse` (`actor.go:731`), `skin_effects.go:180`, and `battle_levels.go:375` do not recognize the shadow as an `npc_template` summon.

### Low
4. **`StrangeShadow` `CommitHP` credit ID and `357221` buff caster**:
   - `Interrupt` (`strange.go:184`) and E2 (`strange.go:513`) passed `self`/`cur` instead of `clone` to `clone.CommitHP`, setting `S1605` `creditID` to Strange instead of the clone (Python `clone.commit_hp(D(0), now)` uses `clone.id`).
   - E1 (`strange.go:548`) applied `357221` to `clone` with `cur` as caster instead of `clone` (Python `clone._buff(357221, ...)` uses `clone.id`).
5. **`skillHit` hardcoded `SkillID: 357201`**:
   - Passed `357201` for Space and R hits instead of `357301` / `357401` / `357221`.

---

## Fixes Applied
1. Added `borrowed bool` and `SetBorrowedMode(borrowed bool)` to `StrangeBehavior`.
2. Guarded `OnSpawn`, `grantShield`, `revealPulse`, `RemoveBuff` (`357111` burst), and `emitCD` against `t.borrowed` (keeping `CooldownPacket` active so `KakashiBehavior` can query `357201`/`357211` and `t.shadow.begin.AtMS + 1000`).
3. Guarded `emitCD(..., changed=false)` when `a.ActiveCaster == self && !changed && slot == a.CurrentSlot && a.DamageContextID != 0` so `HandleInput`/`ExecuteCast` emits `S1572` once via `CooldownPacket`.
4. Set `Name: cur.Name` in `SummonConfig`, `self.NPCTemplateID = 357201`, and `self.HP = cloneDecimal(s.hp)` in `strangeShadowBehavior.OnSpawn`.
5. Passed `clone` as `src` to `clone.CommitHP` in `Interrupt` and E2, and `clone` as caster for `357221` in E1.
6. Parameterized `skillHit` with `skillID` (`357201`, `357221`, `357301`, `357401`).

---

## Shared-File Issues
None. Cross-checked `actor.go` (`357103` +25% CC duration, `357402` exile stasis, `Cleanse`, `HandleInput`, `executeCast`, `CooldownPacket`, `AddBuffShield`), `kakashi.go` (`RejectBuffFalse`, `AllowOnTargetDeath`, `slotCooldownSpec`, `borrowFinished`), `borrowed_e_rules.go` (`10000083`), and `factory.go` (`10000083`, `piercingStep`) — all match Python.

---

## Known Python Bugs (ADR-0005)
1. **Space (`357301`) re-entry multi-trigger (`strange_actions.py:322-338`)**: `cast['inside'] = inside` resets when Strange leaves the field, allowing multiple `167%` energy damage + `2s` silence bursts during the 4s window by stepping out and back in. Preserved in Go.
2. **R (`357401`) on CC-immune target (`strange_actions.py:147-165`)**: If `357402` exile is rejected by CC immunity, `strange_exile_end` still runs immediately at `now` and applies `357403` (blocked if slow-immune) and `357404` (`+100%` basic mark). Preserved in Go.

---

## Skill Description vs Python Discrepancies
1. **`SkillTemplate 357101` vs `SkillTemplate 357401` / XML tables / Python**: `357101` `szDesc` describes reveal range `480` / `1s` and shield explosion `50%` energy attack energy damage, whereas `357401` passive `szDesc`, `EffectTemplate 357131`/`357141`, `BuffTemplate 357121`, and Python (`strange_actions.py:121, 353-356`) use `360` range / `2s` reveal and `25%` true damage + `25%` stacking slow (`1.5s`, up to 3 stacks).
2. **`SkillTemplate 357301` `szDesc2`**: Says `2秒内进入该领域`, whereas `szDesc`, `BuffTemplate 357306` (`iPersistTime=4000`), and Python (`now + 4000`) use `4` seconds.
3. **`BuffTemplate 357403` `iPersistTime`**: XML has `3000ms`, whereas `SkillTemplate 357401` `szDesc` and Python (`strange_actions.py:365`) apply `duration=2000` (2s).
4. **`BuffTemplate 357207` `iPersistTime`**: XML has `500ms`, whereas `SkillTemplate 357201`/`357211` `szDesc` and Python (`strange_actions.py:29, 374`) lock E2 for `1000ms` (`shadow['begin'] + 1000`).
5. **`BuffTemplate 357206` `iCoolTime`**: XML has `iCoolTime=700, iStartClTime=750, iUseNum=4`, whereas `szBuffDesc` and Python (`strange_actions.py:266-267`) pulse every `750ms` (`+750, +1500, +2250, +3000`).
