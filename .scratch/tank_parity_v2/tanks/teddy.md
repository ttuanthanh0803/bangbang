# Parity Review Report: Teddy Bear (`tank_teddy`, `10000032`, `TeddyActions`)

- **Python Oracle**: `server/domain/actions/teddy_actions.py` (plus shared references in `server/domain/battle/tank_actions.py`, `server/domain/battle/battle_runtime.py`, `server/domain/bots/bot_ai01.py`)
- **Go Implementation**: `server-go/internal/domain/tanks/teddy.go`
- **Go Tests**: `server-go/internal/domain/tanks/teddy_parity_test.go`
- **XML Reference**: `TankBaseTemplate_table.xml` (`10000032`), `SkillTemplate_table.xml` (`306100`, `306101`, `306111`, `306201`, `306301`, `306401`, `306411`), `BuffTemplate_table.xml` (`306101`-`306103`, `306311`, `306321`, `306331`, `306341`)

---

## 1. Function Parity Table

| Python (`TeddyActions`) | Go (`TeddyBehavior`) | Status | Notes |
|---|---|---|---|
| `SLOTS = {0: 306100, 1: 306201, 2: 306301}` | `teddySlots` | `match` | Slots 0, 1, 2 only (no R slot 10). |
| `__init__` (`self.cooldowns = {slot: 0 for slot in SLOTS}`) | `OnSpawn` | `diff` (minor) | Deletes slot 10; should also populate `SkillID` on slots 0, 1, 2 in `Cooldowns`. |
| — | `HandlesSlot0Cast` | `match` | Returns `true` so `executeCast` delegates slot 0 to `TeddyBehavior.Cast` (`school='energy'`, `iEgAtk`). |
| `_cooldown(slot)` | `CooldownPacket` | `match` | Emits 26-byte `S1572` (`<IBbQQI`) with `self.CooldownEnd(slot)` and `self.ID`. |
| `on_bullet_hit(flight, target, now)` | `OnBulletHit` | `match` | Applies `306101, 306102, 306103` when `SkillTemplate == 306100`. |
| `_flight(flight, now)` | `HandleFlight` | `diff` | Missing `ProjectileBlockedInArena` + `ActorContact` check on enemies during `306301` flight; `proj.Pos` not updated. |
| `cast(slot, start, dest, target_id, now)` | `Cast` | `diff` | 1) `startSlotCooldown` emits extra `S1579` and duplicate `S1572` (plus `skillCooldown` ignores `self.SkillCooldown` if `ActiveCaster == nil`); 2) Slot 1 ally filter uses `!cand.IsNPC` instead of `!cand.IsMapObject`; 3) Slot 1 calls `self.Cleanse(a, nowMS)` instead of removing only `iAspect == "-1"` buffs. |

---

## 2. Go-vs-Python Findings

### High Severity

1. **Missing `ProjectileBlockedInArena` check during Space (`306301`) flight** (`server-go/internal/domain/tanks/teddy.go:55-59` vs `server/domain/actions/teddy_actions.py:37-44`):
   - Python checks `self.projectile_blocked(target, now) and actor_contact(start, end, target, previous, now) is not None` for every alive enemy in `self.arena.actors.values()`, expiring the projectile (`ExpiredBullets`) if blocked/dodged.
   - Go only calls `a.CheckAbsorbed(...)` (which handles `ProjectileAbsorber` such as Zoro `351401`, Tsubasa `386111`, Aquaman dash shield), completely skipping `self.ProjectileBlockedInArena(a, target, proj.Basic, nowMS)` (Daredevil `10000115` `DodgeProjectile`, and buff shields `323401`, `382121`, `334212`, `341401`, `318402`).

2. **Slot 1 (`306201`) ally heal filter excludes allied summons/robots/NPCs** (`server-go/internal/domain/tanks/teddy.go:127` vs `server/domain/actions/teddy_actions.py:98`):
   - Python filters allies with `not a.info.get('map_object')`, allowing allied summons, robots, turrets, and PvE NPC allies to receive the 20% max-HP heal.
   - Go uses `!cand.IsNPC`, which wrongly excludes all allied summons/robots/NPCs (in Go, `IsMapObject` is the specific flag for `map_object`, while `IsNPC` is set on summons/robots/NPCs as well).

3. **Slot 1 (`306201`) uses `self.Cleanse` instead of `iAspect == "-1"` buff removal** (`server-go/internal/domain/tanks/teddy.go:144` vs `server/domain/actions/teddy_actions.py:104-109`):
   - Python explicitly iterates `list(self.active_buffs)` and removes only self-owned buffs whose `BuffTemplate_table.xml` `iAspect` equals `'-1'`.
   - Go calls `self.Cleanse(a, nowMS)`, which additionally removes non-`-1` marks (`344207`, `344211`, `368305`, `368405` when `SourceID != self.ID`) and notifies `CleanseTargetObserver` (`OnTargetCleanse`, clearing Naruto `e_hits` and Dracula `link`/`stat_loans`).

### Medium Severity

4. **Duplicate cooldown packets & `skillCooldown` fallback in `Cast`** (`server-go/internal/domain/tanks/teddy.go:108` vs `server/domain/actions/teddy_actions.py:76-78, 136`):
   - Python sets `self.cooldowns[slot]` and returns a single `S1572` packet (`[self._cooldown(slot)]`).
   - Go calls `startSlotCooldown(a, self, skillID, slot, baseCD, nowMS)`, which emits `S1579` (for `ID == 1`) + `S1572`, and then `actor.go:executeCast` emits a second `S1572` via `TeddyBehavior.CooldownPacket`. Additionally, `skillCooldown` falls back to `a.Calc.CooldownMS(baseMS, empty)` if `Cast` is called directly without `executeCast` (`a.ActiveCaster == nil`).

### Low Severity

5. **`OnSpawn` does not initialize `SkillID` on slots 0, 1, 2; `HandleFlight` does not update `proj.Pos`; `baseCD` map allocation** (`server-go/internal/domain/tanks/teddy.go:27-29, 54, 107`):
   - Ensuring slots 0, 1, 2 carry `SkillID` (`306100`, `306201`, `306301`) in `OnSpawn` keeps `self.Cooldowns` consistent with `SLOTS`.
   - Updating `proj.Pos = end` in `HandleFlight` keeps projectile position accurate during flight.
   - Replacing the per-cast `map[int]int64{...}[slot]` literal with a `switch` avoids unnecessary map allocation.

---

## 3. Fixes Applied

- Updated `OnSpawn` to delete slot 10 and populate `SkillID` on slots `0, 1, 2`.
- Updated `HandleFlight` to update `proj.Pos = end` and check `self.ProjectileBlockedInArena(a, target, proj.Basic, nowMS)` followed by `arena.ActorContact(start, end, target, prevMS, nowMS, geometry.TankContactRadius)` across `a.ActorsInOrder()` (matching Python's evaluation order and `ExpiredBullets` emission).
- Updated `Cast`:
  - Replaced `startSlotCooldown` with `self.SkillCooldown(a, baseCD, slot)` + `self.SetCooldown(slot, skillID, endMS)` (and single `S1572` emission only when `a.ActiveCaster != self`).
  - Changed slot 1 ally filter from `!cand.IsNPC` to `!cand.IsMapObject`.
  - Replaced `self.Cleanse(a, nowMS)` with explicit iteration over `self.Buffs.Values()` removing only buffs whose `BuffTemplate_table.xml` `iAspect` is `"-1"`.
- Added regression parity tests in `server-go/internal/domain/tanks/teddy_parity_test.go` covering:
  - Basic hit (`306100`) energy damage, `306101/306102/306103` armor+slow debuffs, and single `S1572` cooldown packet (no `S1579`, no duplicate `S1572`).
  - Slot 1 (`306201`) castable while stunned (blocked by silence), heals self + 2 nearest allies (including allied summons/NPCs, excluding `IsMapObject`, `(dist, id)` tiebreaker), heals before cleansing `iAspect == "-1"` (wound still reduces self-heal), and does NOT clear `344207` (`iAspect=1`) or trigger `OnTargetCleanse`.
  - Slot 2 (`306301`) range (`<=528`), travel time (`1000ms` vs `870ms` with `10400233`), `ProjectileBlockedInArena` expiry (`323401` / Daredevil), split radii (`<=216` energy damage, `<=144` `306311/306321/306331/306341` silence + armor shred + reduction suppression), detonation after caster death, and `ShiftAll` pause/resume mid-flight.

---

## 4. Shared-File Issues (Deferred to Phase 3)

- `server-go/internal/domain/bots/profiles_ai01_20.go:1276`: `case 10000032` in bot `support_choices` filters allied E-heal recipients with `cand.NPCTemplateID == 0`, whereas Python `server/domain/bots/bot_ai01.py:79` filters with `not a.info.get('map_object')`.
- `server-go/internal/domain/tanks/kit_helpers.go:77`: `startSlotCooldown` emits both `S1579` and `S1572`, which causes duplicate cooldown packets when combined with `actor.go:executeCast` calling `CooldownPacket` (still used by `starlord.go:361`).

---

## 5. Known Python Bugs (ADR-0005)

- **E (`306201`) heals before cleansing `iAspect == '-1'` and skips `self.cleanse(now)`**: In `server/domain/actions/teddy_actions.py:102-109`, Teddy applies `restore_hp` before removing `iAspect == '-1'` debuffs (so an active wound debuff on Teddy reduces its own banana heal before being cleansed), and manually filters `iAspect == '-1'` instead of calling `TankActions.cleanse(now)` (so `iAspect == '1'` marks like `344207/344211/368305/368405` and `cleanse()` hooks for Naruto/Dracula are not cleared). Ported faithfully to Go.
- **Space (`306301`) AoE omits `is_area_targetable()`**: In `server/domain/actions/teddy_actions.py:50-58`, detonation hits enemies regardless of stealth (`is_area_targetable`), only checking `target.alive`, `target.camp != self.camp`, and `distance <= 216`. Ported faithfully to Go.

---

## 6. Skill Description vs Python Discrepancies

1. **Passive (`306101` 可爱小熊)**: XML `szDesc`/`szDesc2` state basic hits reduce target Physical and Energy Armor by 20% for 4s (non-stacking), omitting the 20% movement speed slow (`Buff 306103`). Python applies `(306101, 306102, 306103)` (armor + energy armor + move speed `-20%`), matching `Buff 306101` `szBuffDesc` and `teddy_actions.py` docstring (`"basic slow and split Space radii are user decisions"`).
2. **Basic (`306100` 泰迪炮弹)**: XML `szDesc` has generic physical/basic boilerplate (`基础属性伤害`, `nProperty=1`), while Python uses `school='energy'` and `iEgAtk`.
3. **Space (`306301` 玩具暴动)**: XML `szDesc`/`szDesc2` describe a single explosion radius `216` applying damage, 3s silence, 40% armor shred, and damage-reduction suppression; Python intentionally splits the radii: energy damage (`3.79 * iEgAtk`) hits within `216`, while debuffs `(306311, 306321, 306331, 306341)` apply only within `144`.
4. **Unused XML Skills (`306111`, `306401`, `306411`)**: Present in `SkillTemplate_table.xml` as leftover/unused templates (`生命脉动释放`, `野性汲取`, `持续释放技能`), but `TankBaseTemplate_table.xml` for `10000032` leaves `nSkill4` empty and Python only registers slots `0, 1, 2`.
