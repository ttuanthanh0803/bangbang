# Parity Review Report: `wukong` (`10000036`, `WukongActions` -> `WukongBehavior`)

- **Python Oracle**: `server/domain/actions/wukong_actions.py` (212 lines)
- **Go Implementation**: `server-go/internal/domain/tanks/wukong.go` (355 lines)
- **Go Tests**: `server-go/internal/domain/tanks/wukong_parity_test.go`
- **Cross-Repo References Checked**:
  - `server/domain/battle/tank_actions.py` (`310122` slow override `-0.4` at L480; `310203` 50% DR at L1069)
  - `server/domain/battle/battle_runtime.py` (`10000036` in supported tanks set at L70)
  - `server/domain/battle/kakashi_borrowing.py` / `borrowed_e.py` / `borrowed_e_rules.py` (`10000036` disabled `_empower`, `on_skill_damage` E refund scale 1)
  - `server/domain/bots/bot_ai04.py`, `bot_ai19.py` (bot AI checks `310111` and `310211`)
  - `data/xmlpack/SkillTemplate_table.xml`, `BuffTemplate_table.xml`, `EffectTemplate_table.xml` (`310xxx`)
  - `server-go/internal/domain/arena/actor.go`, `arena.go`, `tanks/borrowed_e_rules.go`, `tanks/kakashi.go`

---

## Function Parity Table

| Python (`WukongActions`) | Go (`WukongBehavior`) | Status | Notes |
|---|---|---|---|
| `SLOTS` | `wukongSlots` | `match` | `{0: 310100, 1: 310201, 2: 310301, 10: 310401}` |
| `__init__` | `NewWukongBehavior` | `match` | `ready`, `vanish` nil initially |
| (capability) | `HandlesSlot0Cast` | `extra-in-go` | Required by `actor.go:executeCast` to prevent fallback to default `Shoot` on rejected slot-0 casts |
| (capability) | `IsReady` | `extra-in-go` | Helper exposing `t.ready != nil` |
| (borrowed mode) | `SetBorrowedMode` | `extra-in-go` | Suppresses `_empower` when piloted by Kakashi's borrowed E |
| `_cooldown(slot, changed)` | `CooldownPacket`, `emitCD` | `match` | Overrides slot `0` skill to `310121` when `!t.borrowed && HasBuff(310111)`; `emitCD` uses S1579 when `changed && ID == 1`, else S1572. Note minor shared-file ordering difference in `actor.go:executeCast` (see Shared-File Issues) |
| `on_spawn(now)` | `OnSpawn` | `match` | Resets `ready`/`vanish`, applies `310101`, emits S1579 slot 0 `310100` |
| `_empower(now)` | `empower` | `match` | No-op when `t.borrowed`; otherwise applies `310111`, `310112`, emits slot 0 CD `310121` |
| `_stop_packets(packets, pos)` | (inline `SyncSpeed` + `EncodeStopMove`) | `match` | Stops tween at authoritative pose and syncs `speed=0` |
| `remove_buff(template, now)` | `RemoveBuff` | `match` | When `310111` removed/expired, removes `310112` and (if not borrowed) emits slot 0 CD `310100` |
| `_speed(now)` | `SpeedOverride` | `match` | Returns `0, true` while `ready != nil \|\| vanish != nil` |
| `blocked(action, now)` | `Blocked` | `match` | Blocks all actions while `ready != nil \|\| vanish != nil` |
| `info['untargetable']` | `IsUntargetable` | `match` | `t.vanish != nil` |
| `info['damage_immune']` | `DamageImmune` | `match` | `t.vanish != nil` (blocks all schools including true & periodic) |
| `reject_buff(row, source, now)` | `RejectBuff` | `match` | Rejects enemy buffs while `t.vanish != nil` |
| `cc_immune(now, slow=False)` | `CCImmune` | `match` | Immune to all CC (including slows) while `t.vanish != nil` |
| `on_skill_damage(source, hit, now)` | `OnSkillDamage` | `match` | Guards `Alive && PotentialDamage > 0 && HasBuff(310204)`; removes `310204`; reduces slots `1` and `10` remaining CD by `25%` (`pycompat.Round(rem * 0.75)`); grants shield `310223` (`MaxHP * 0.25`) |
| `interrupt(now)` | `Interrupt` | `match` | Emits `S1583` & clears `ready`; if `!Alive && vanish != nil`, removes all vanish objects (`ExpiredBullets`) and clears `vanish`; calls `SyncSpeed` |
| `update(now)` | `Update` | `match` | Calls `Interrupt` if `ready != nil && SkillSealed(ready.slot)` |
| `_event('wukong_hit')` | `a.Queue(nowMS+delay, ...)` (`slot` 0 / 10) | `match` | Checks `ready == cast && Alive && Generation == cast.generation`; emits `S1564` skill; `inCone(192, 180)` with `2.0x` physical `Basic: true` `Lifesteal: 0.25` + `310122, 310123` for slot 0, or `dist <= 216` with `1.77x` physical + `310402` + `empower` for slot 10; `SyncSpeed` |
| `_event('wukong_land')` | `a.Queue(nowMS+700, ...)` (`slot` 2) | `match` | Checks `vanish == cast && Alive && Generation == cast.generation`; clears `vanish`, removes `310302`, `dist <= 192` `4.87x` physical + `310312` + `empower` + `SyncSpeed` |
| `cast(slot, start, dest, target_id, now)` | `Cast` | `match` | Slot/blocked/sealed/CD/inside/start==dest guards; `cancelledE` settles `MoveDestination`, clears `Motion`/`ForcedUntil`, removes `310211`; slot 0 shoot (`310100`) or empowered ready (`310121`, 10ms); slot 10 ready (`310401`, 100ms); slot 1 E dash (`384px` fixed, `960 px/s`, `kind=3`, `310202/203/204/211`, `empower`); slot 2 Space blink (`264px` clamped, 3 objects `310302/304/305`, `310302` buff, 700ms `wukong_land`) |

---

## Go-vs-Python Findings

No `critical`, `high`, or `medium` Go-vs-Python logic bugs were found inside `server-go/internal/domain/tanks/wukong.go`.
All combat formulas (`2.0`, `1.77`, `4.87`, `0.25` lifesteal, `0.25` shield, `0.75` remaining CD via `pycompat.Round`), geometry (`aimedPoint` fixed/clamped, `inCone(192, 180)`, `dist <= 216`, `dist <= 192`, `BlinkDestination`), buff IDs (`310101`, `310111`, `310112`, `310122`, `310123`, `310202`, `310203`, `310204`, `310211`, `310223`, `310302`, `310312`, `310402`), object lifetimes (`360/700/1350`), `cancelledE` motion cancellation, `PrepareDisplacement`, `Interrupt`, `Update`, `ShiftAll` safety, and `Kakashi` borrowed-E compatibility (`SetBorrowedMode`, `OnSkillDamage`) match `server/domain/actions/wukong_actions.py`.

---

## Fixes Applied

- No code changes were needed in `server-go/internal/domain/tanks/wukong.go`.
- Expanded `server-go/internal/domain/tanks/wukong_parity_test.go` with end-to-end `arena.HandleInput` tests calibrated against Python `WukongActions` oracle outputs covering:
  - Spawn passive `310101` & initial `S1579` cooldown packet
  - Unempowered basic shot (`310100`) vs Empowered sweep (`310121`: 10ms windup, `2x` physical, `25%` lifesteal, `-40%` slow `310122`, `310123`, consuming `310111`/`310112`)
  - `E` (`310201`) fixed `384px` dash, buffs `310202/203/204/211`, `OnSkillDamage` reactive 25% CDR on slots 1 & 10 + 25% MaxHP shield `310223`, basic/expired/lethal non-triggers, and `cancelledE` mid-dash cast cancellation
  - `R` (`310401`) 100ms windup (`IsReady`, speed 0, blocked), `1.77x` AoE + `310402` stun + empower, plus stun/silence `Interrupt` emitting `S1583`
  - `Space` (`310301`) blink + 700ms vanish (`IsUntargetable`, `DamageImmune`, `CCImmune`, `RejectBuff`, 3 spawned objects `310302/304/305`) + landing `4.87x` AoE + `310312` stun, plus death-while-vanished object cleanup
  - Respawn + `ShiftAll` pause/resume clock shifting and generation guard on pre-death timers

---

## Shared-File Issues (deferred to Phase 3)

1. **`server-go/internal/domain/arena/actor.go:3543` (`executeCast`)**:
   - `executeCast` emits `t.Behavior.CooldownPacket` *after* `Behavior.Cast` returns `true`, whereas Python emits `self._cooldown(slot)` inside `cast()` *before* `remove_buff(310111)` runs. For Wukong's empowered slot-0 sweep (`310121`), `310111` has already been removed by the time `executeCast` calls `CooldownPacket`, so Go emits `S1579(310100)` then `S1572(310100)` instead of Python's `S1572(310121)` then `S1579(310100)`.
2. **`server-go/internal/domain/arena/arena.go:908-914` (`Step`)**:
   - Unlike Python `BattleArena.tick` (`battle_runtime.py:568-570`), Go `Step` does not set `a.DamageContextID` per scheduled event callback, so multi-target hits inside `wukong_hit` (`slot == 0`) with crit-rate crystals (attr 27) roll crystal crit per target instead of sharing one crit key across the sweep.

---

## Known Python Bugs (ADR-0005)

1. **`wukong_actions.py:104` (Empowered sweep double-crit potential)**:
   - Empowered basic sweep (`310121`) sets `raw = cast['power'] * D(2)` AND calls `self.damage(..., basic=True)` without `critical_handled=True`, allowing crit-rate crystals (attr 27) to roll an additional critical multiplier on top of the baked `2x` sweep. Faithfully preserved in `wukong.go:248-256`.
2. **`wukong_actions.py:129` (Missing building damage reduction on Space)**:
   - `wukong_land` (`310301`) deals full `4.87 * power` damage to all `enemies(self, area=True)` without implementing XML's `nBuildingAmend=50` reduction against buildings/map objects. Faithfully preserved in `wukong.go:340`.

---

## Skill Description vs Python Discrepancies

1. **`SkillTemplate_table.xml [310301]` & `EffectTemplate_table.xml [310311]` (`nBuildingAmend=50`)**:
   - XML states `"对建筑造成的伤害降低50%"` (`nBuildingAmend=50`), but Python (`wukong_actions.py:129`) deals full `4.87 * power` damage to buildings/map objects.
2. **`SkillTemplate_table.xml [310101]` vs `[310401]` vs `BuffTemplate_table.xml [310122]`**:
   - `310101` `szDesc` specifies 40% slow for 1s and no lifesteal; `310401` `szDesc` (R passive) specifies 25% lifesteal and 50% slow; `BuffTemplate 310122` has `fEffectValA=-0.5` (50% slow). Python (`wukong_actions.py:108` + `tank_actions.py:480`) always grants 25% lifesteal from spawn (even without R) and overrides `310122` slow to `-0.4` (40%).
3. **`BuffTemplate_table.xml [310204]`**:
   - `szBuffDesc` says `"降低E技能和R技能50%冷却"`, whereas `SkillTemplate [310201]` `szDesc`, `EffectTemplate [310221]/[310222]` (`nEffectValB=25`), and Python (`wukong_actions.py:64`) reduce E and R remaining cooldowns by 25% (`* 0.75`).
4. **`BuffTemplate_table.xml [310211]`**:
   - XML `iPersistTime=1000`, whereas Python (`wukong_actions.py:194`) overrides `310211` duration to the computed E dash duration (`max(1, round(dist * 1000 / 960))`).
5. **`SkillTemplate_table.xml [310121]`**:
   - XML `iRange=48`, whereas `EffectTemplate [310121]` and Python (`wukong_actions.py:97`) use cone radius `192` and `180` degrees.
6. **`BuffTemplate_table.xml [310112]`**:
   - Python (`wukong_actions.py:30`) applies `+300%` attack speed buff `310112` alongside `310111` whenever empowered, which is not mentioned in `310101` or `310401` `szDesc`.
