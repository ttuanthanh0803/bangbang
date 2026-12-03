# Tank Parity Review: Ichigo (`tank_ichigo`, `10000064`)

- **Python Oracle**: `server/domain/actions/ichigo_actions.py` (`IchigoActions`), `server/domain/battle/borrowed_e_rules.py`, `server/domain/battle/melee_common.py`, `server/domain/bots/bot_ai11.py`
- **Go Implementation**: `server-go/internal/domain/tanks/ichigo.go` (`IchigoBehavior`)
- **Go Tests**: `server-go/internal/domain/tanks/ichigo_parity_test.go`
- **XML Reference**: `TankBaseTemplate_table.xml` (`10000064`), `SkillTemplate_table.xml` (`339100`, `339101`, `339106`, `339121`, `339201`, `339301`, `339305`, `339306`, `339401`), `BuffTemplate_table.xml` (`339101`–`339402`), `EffectTemplate_table.xml` (`339100`–`339402`)

---

## Function Parity Table

| Python (`IchigoActions`) | Go (`IchigoBehavior`) | Status | Notes |
|---|---|---|---|
| `SLOTS`, `__init__` | `ichigoSlots`, `NewIchigoBehavior` | `match` | `{0: 339100, 1: 339201, 2: 339301, 10: 339401}`, `eCount = 3` |
| `_skill(slot, now)` | `skill(self, slot, nowMS)` | `match` | Slot 0 (`339121` > `339106` > `339100`), Slot 2 (`339306` > `339301`), Slot 10 (`339305` > `339401`) |
| `_cooldown(slot, changed)` | `CooldownPacket`, `emitCD`, `syncCooldownSlots`, `syncECharge` | `match` | `1579` when `changed && id==1`, `1572` otherwise; `end=0` for `339306`; deterministic slot order cleanup in `syncCooldownSlots` |
| `_resource(delta)` | `resource`, **missing `AddResource`** | `diff` | Missing `arena.ResourceProvider` (`AddResource`); `resource` checks `InStasis` instead of `NoelBoxID != 0` |
| `on_spawn(now)` | `OnSpawn(a, self, nowMS)` | `match` | `MP=150`, buffs `339101`/`339102`, `1579/1572` for `0,2,10`, `+5` MP every 3000ms |
| `_empower(now)` | `empower(a, self, nowMS)` | `match` | Applies `339111` + `emitCD(0, true)`; gated by `!t.borrowed` |
| `_hit(target, power, now, critical_display)` | `hit(a, self, target, power, critDisplay, nowMS)` | `match` | Deals physical damage; if `!t.borrowed && HPLoss > 0 && alive && ICD elapsed`, sets +500ms ICD and applies `339112/339113/339114` |
| `remove_buff(template, now, expired)` | `RemoveBuff(a, self, buff, nowMS)` | `match` | Emits `emitCD(slot, true)` and `emitCD(slot, false)` for `339111/339308/339303/339302` |
| `cleanse(now)` | `cleanseAll(a, self, nowMS)` | `diff` | Minor fallback missing if XML row missing and `b.EffectType` is set |
| `_speed(now)` | `SpeedOverride(a, self, nowMS)` | `match` | Returns `(0, true)` during `vanish` |
| `blocked(action, now)` | `Blocked(a, self, action, nowMS)` | `match` | True during `vanish` or base blocked |
| `cc_immune(now, slow)` | `CCImmune(a, self, slow, nowMS)` | `match` | True during `vanish` |
| `reject_buff(row, source, now)` | `RejectBuff(a, self, spec, nowMS)` | `match` | Rejects enemy buffs during `vanish` |
| `is_untargetable()`, `damage_immune()` | `IsUntargetable`, `DamageImmune` | `match` | True during `vanish` |
| `_end_vanish(now)` | `endVanish(a, self, nowMS)` | `match` | Clears `vanish`, removes `339336`/`339346`, removes object `339327`, calls `SyncSpeed` |
| `interrupt(now)` | `Interrupt(a, self, reason, nowMS)` | `match` | No-op while alive & vanished; otherwise clears `ready`, calls `endVanish` if dead |
| `update(now)` | `Update(a, self, nowMS)` | `diff` | Multi-charge regeneration emits single `emitCD` outside loop instead of once per regenerated charge |
| `_blade`, `_flight` | `HandleFlight` | `match` | `339201` dummy timer; `339100`/`339106`/`339305`/`339401` via `piercingStep` |
| `_enhanced(start, dest, now)` | `enhanced(a, self, start, dest, nowMS)` | `match` | `408x72` strip, water-wall LoS check, tip `>240` (`1.5x` + `339122`), clears `339210`, applies `339127`, heal+15 MP on HP loss, consumes `339111` |
| `_airborne(target, now)` | `airborne(a, target, nowMS)` | `match` | Checks active buff with `nBuffShowType == 1` |
| `_event` (`ichigo_step`, `ichigo_energy`, `ichigo_form`, `ichigo_cut`) | Inline `a.Queue` callbacks (`stepEnergy`, `Cast`, `stepCut`) | `match` | Generation/pointer guards match |
| `_start_step`, `cast` | `Cast(a, self, req, nowMS)` | `diff` | Black Cut (`339306`) applies `339306` to targets before setting `t.vanish = van` |
| `borrowed_e_rules.py` (`ichigo_hit`, `_empower`) | `SetBorrowedMode`, `!t.borrowed` guards | `match` | Isolated from Ichigo passives/slot overwrites |

---

## Go-vs-Python Findings

### High
1. **Missing `arena.ResourceProvider` (`AddResource`) on `IchigoBehavior`** (`server-go/internal/domain/tanks/ichigo.go:155-170`):
   - Python calls `target._resource(delta)` from external kits (e.g., Medusa basic/R energy drain `-5`/`-10`, Doraemon R `+30`, TimeGoddess R `+100`).
   - In Go, external resource callers type-assert `target.Behavior.(arena.ResourceProvider)`. Because `IchigoBehavior` did not implement `AddResource`, all external energy drains/grants silently failed on Ichigo.
2. **Broken build in `ichigo_parity_test.go`** (`server-go/internal/domain/tanks/ichigo_parity_test.go:315,395`):
   - Uses `combatmath.SchoolPhysical` and `combatmath.SchoolTrue` without importing `github.com/bangbang/server-go/internal/domain/combatmath`.

### Medium
3. **`resource()` suppresses MP changes under `InStasis` instead of `NoelBoxID != 0`** (`server-go/internal/domain/tanks/ichigo.go:156`):
   - Python `_resource` only checks `if getattr(self, 'noel_box', None): return []`.
   - Go checked `self.InStasis(nowMS)`, which also suppresses MP regen/grants during `DoraTravel` or Strange buff `357402`.
4. **Black Cut (`339306`) sets `t.vanish` after applying `339306` to targets** (`server-go/internal/domain/tanks/ichigo.go:575-586`):
   - Python (`ichigo_actions.py:375-384`) sets `self.vanish` (making Ichigo untargetable, damage-immune, CC-immune, and immune to enemy buffs) *before* applying `339306` to targets.
   - Because `ApplyBuff` synchronously invokes `target.Behavior.OnControl`, Go left Ichigo non-vanished if a target's `OnControl` reacted during `339306` application.

### Low
5. **`Update()` multi-charge regen packet count & loop guard** (`server-go/internal/domain/tanks/ichigo.go:304-317`):
   - Python appends `self._cooldown(1)` per iteration of `while self.e_next_charge and self.e_next_charge <= now`. Go emitted only one packet after the loop.
6. **`cleanseAll()` XML fallback & `syncCooldownSlots()` iteration order** (`server-go/internal/domain/tanks/ichigo.go:84,244`):
   - `cleanseAll` ignored `b.EffectType` if `BuffTemplate_table.xml` lookup returned 0; `syncCooldownSlots` iterated `ichigoSlots` Go map instead of fixed slice `[0, 1, 2, 10]`.

---

## Fixes Applied

1. Added `AddResource(a *arena.Arena, self *arena.TankActor, delta int, nowMS int64)` to `IchigoBehavior` implementing `arena.ResourceProvider`, and changed `resource()` stasis guard from `self.InStasis(nowMS)` to `self.NoelBoxID != 0`.
2. In `Cast()` for Black Cut (`339306`), moved `t.vanish = van` initialization before the loop applying `339306` to targets.
3. In `Update()`, moved `t.syncECharge(self)` and `t.emitCD(a, self, 1, false, nowMS)` inside the charge-regeneration loop and ensured `t.eNextCharge.Clear()` when `t.eCount >= 3`.
4. In `cleanseAll()`, added fallback `if et == 0 { et = b.EffectType }`; in `syncCooldownSlots()`, iterated `[]int{0, 1, 2, 10}` deterministically.
5. Fixed missing `combatmath` import in `ichigo_parity_test.go` and added parity regression tests for `ResourceProvider` (Medusa/Doraemon/NoelBox vs DoraTravel), Black Cut `vanish` ordering on `OnControl`, and multi-charge regeneration.

---

## Shared-File Issues

- `server-go/internal/domain/bots/profiles_ai01_20.go:343` (`case 10000064: // AI11 Ichigo`):
  - Currently sets `sample.Airborne = hasBuffType(types, 66) || target.HasBuff(339211, nowMS)` (type `66` is silence and `339211` does not exist), whereas Python `server/domain/bots/bot_ai11.py:25` calls `actor._airborne(target, now)` checking `nBuffShowType == '1'`. (Not edited per strict file-edit boundary.)

---

## Known Python Bugs (ADR-0005)

- None identified (passive/skill behavior in `ichigo_actions.py` is self-consistent and intentional; differences from XML tooltips are documented below).

---

## Skill Description vs Python Discrepancies

1. **`339121` (`剑压` / Enhanced Slash) Range, Tip Multiplier, and Energy Restore**:
   - `SkillTemplate_table.xml` (`339121`) lists `iRange=336, iSelectRange=336` and its Chinese `szDesc` states `+25` energy restore; `339101` `szDesc2` states "double damage" (`2.0x`) on the tip.
   - Python (`ichigo_actions.py:182, 188, 198`) uses strip length `408` (width `72`, inner `240`), `1.5x` tip damage, and `+15` energy restore (matching `EffectTemplate_table.xml` `339121`/`339126` and `339101`/`339401` Vietnamese `szDesc`).
2. **`339201` (`鬼影步` / Shunpo) Speed Bonus & Ghosting**:
   - `SkillTemplate_table.xml` `339201` `szDesc` omits the movement speed buff and unit-collision ignore (`339206`), and `BuffTemplate_table.xml` `339204` `szBuffDesc` states `+50%` speed.
   - Python applies `339205` (`+100%` speed decaying by `-10%` per `400ms` over `2000ms` per XML data) and `339206` (`nEffectType=33`).
3. **`339306` (`黑流突刺` / Black Cut) Per-Slash Damage Ratio**:
   - `SkillTemplate_table.xml` `339306` `szDesc` and `EffectTemplate_table.xml` `339356` list `1.40` (`140%` AD per slash), whereas `SkillTemplate_table.xml` `339301` `szDesc` specifies 4 hits of `75%` AD with guaranteed crits.
   - Python (`ichigo_actions.py:266-268`) uses `0.75 * 2 = 1.50` AP per slash with `critical_display=True`.
