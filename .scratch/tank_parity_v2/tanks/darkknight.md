# Logic Parity Report — Dark Knight (`tank_darkknight`, `10000030`)

- **Python Oracle**: `server/domain/actions/darkknight_actions.py` (`DarkKnightActions`)
- **Go Implementation**: `server-go/internal/domain/tanks/darkknight.go` (`DarkKnightBehavior`)
- **Go Parity Tests**: `server-go/internal/domain/tanks/darkknight_parity_test.go`
- **XML Reference**: `TankBaseTemplate_table.xml` (`10000030`), `SkillTemplate_table.xml` (`305100`, `305101`, `305201`, `305221`, `305301`, `305401`, `305411`), `BuffTemplate_table.xml` (`305100..305102`, `305110..305112`, `305201..305205`, `305211`, `305221`, `305301`, `305313..305314`, `305401..305404`)
- **Pre-existing Baseline Failure**: `TestGoldenDiffAll81M6Tanks/10000030_DarkKnightActions` failed at `1000800ms` because commit `5746057b` removed `OnDamage` and `RemoveBuffByTemplate(305202)` on non-slot-1 casts in `darkknight.go`.

---

## Function Parity Table

| Python (`DarkKnightActions`) | Go (`DarkKnightBehavior`) | Status | Notes |
|---|---|---|---|
| `SLOTS` | `darkKnightSlots` | `match` | `{0: 305100, 1: 305201, 2: 305301, 10: 305401}` |
| `__init__` | `NewDarkKnightBehavior`, `OnSpawn`, `syncCooldownSlots`, `HandlesSlot0Cast`, `IsReady` | `diff` | `syncCooldownSlots` iterates `range darkKnightSlots` (non-deterministic map order) instead of `[0, 1, 2, 10]` |
| `attr_bonus` | `AttrBonus` | `match` | Returns `impactPen` override if set, else `0.25` when `305201` active for attr `34` |
| `_deal` | `dealWithPen` | `match` | Sets `impactPen`, calls `Damage` (`SchoolPhysical`, `Basic`, `Periodic`), resets in `defer` |
| `_cooldown` | `CooldownPacket`, `emitCD` | `match` | `1572` with `SLOTS[slot]`, `slot`, `-1`, `CooldownEnd(slot)`, `0`, `self.ID` |
| `is_untargetable` | `IsUntargetable` | `match` | `HasBuff(305202)` and true sight (`32`) absent |
| `remove_buff` | `RemoveBuff` | `match` | On `305202` removal/expiry: removes `305201, 305203, 305204, 305205`, sets slot 1 CD (`8000` with CDR), emits `1572` |
| `on_damage` | *(missing)* | `missing-in-go` | Removed in `5746057b`; Python breaks stealth `305202` whenever `hit.hp_loss > 0` |
| `interrupt` | `Interrupt` | `match` | Clears `channel`, emits `1583 (self.ID, 305401)`, removes `305401..305404`; if `!Alive`, removes `305202` |
| `on_control` | `OnControl` | `diff` | Uses `0` default instead of `buff.EffectType` when `a.Catalog` row is unavailable |
| `_poison` | `poison` | `match` | Rejects on `!Alive` or `RejectBuff(nEffectType=60)`, cycles `305100..305102`, refreshes `3s`, applies `305112` |
| `_dart_hit` | `dartHit` | `diff` | Uses `len(proj.Hits)-1` instead of `len(proj.HitsGen)-1`; `piercingStep` populates `HitsGen`, so pierce decay never ran |
| `_flight` | `HandleFlight` | `match` | `305411` pierces, `305100` does not pierce, `contact_radius=36.0` |
| `_event` (`dark_poison`) | `stepPoison` | `match` | `1% * count` physical periodic damage with snapshotted `pen` every `1000ms` up to `3000ms` |
| `_event` (`dark_space_tick`) | `stepSpaceTick` | `match` | `0.9 * power` physical periodic damage every `1000ms` for 5 ticks while `305301` version matches |
| `_event` (`dark_dart`) | `stepDart` | `match` | Fires `305411` (`basic=True`, `through_walls=True`) every `200ms` x5 from `PositionAt(dueMS)` |
| `_event` (`dark_channel_end`) | inline `a.Queue` in `Cast` slot 10 | `match` | Calls `Interrupt` at `+1000ms` if `t.channel == ch` |
| `_event` (`dark_warning`) | `stepWarning` | `match` | At `+1000..+4000ms`, emits `305221` scene event & applies `305221` to enemies (`!IsUntargetable`) within `480px` |
| `cast` | `Cast` | `diff` | 1) Missing `RemoveBuffByTemplate(305202)` for `slot != 1` (removed in `5746057b`); 2) Slot 2 missing `!tgt.IsAreaTargetable(a, nowMS)`; 3) Slot 2 passes `dir=0` to `SetMotion`, emitting an extra `MoveEvent(start)` before `emitMoveScene(..., dest, 960, 4)` |

---

## Go-vs-Python Findings

### Critical
1. **Missing `OnDamage` hook (`darkknight.go`)**: Commit `5746057b` deleted `OnDamage`. In Python (`darkknight_actions.py:66-67`), taking any HP loss (`hit.hp_loss > 0`) calls `self.remove_buff(305202, now)`, ending E stealth, removing `305201, 305203..305205`, and starting E's `8000ms` (with CDR) cooldown.
2. **Missing stealth break on `slot != 1` in `Cast` (`darkknight.go:243-246`)**: Commit `5746057b` deleted `if slot != 1 { self.RemoveBuffByTemplate(a, 305202, nowMS) }` after snapshotting `pen`. This directly breaks `TestGoldenDiffAll81M6Tanks/10000030_DarkKnightActions` at `1000800ms` (casting Space while stealthed must snapshot `0.25` pen and immediately break `305202` / `305201..305205` and start slot 1 cooldown).
3. **Broken R dart pierce damage decay in `dartHit` (`darkknight.go:211`)**: `dartHit` loops `i < len(proj.Hits)-1`, whereas `piercingStep` (`factory.go:469`) records hit targets in `proj.HitsGen` and leaves `proj.Hits` empty. Consequently `len(proj.Hits)-1 == -1`, so R's piercing darts (`305411`) dealt 100% damage to every pierced target instead of multiplying by `0.5` per pierced target (`0.5^(len(HitsGen)-1)`).

### High
4. **Slot 2 (`305301`) missing `IsAreaTargetable` filter (`darkknight.go:287`)**: Python iterates `enemies(self, area=True)`, which checks `a.is_area_targetable()`. Go omitted `!tgt.IsAreaTargetable(a, nowMS)`, allowing Space to hit stealthed (`358902`), untargetable, and stasis enemies. (Verified directly against `BattleArena` in Python: a `358902`-stealthed enemy has `is_area_targetable() == False` and is NOT hit by DarkKnight Space.)
5. **Slot 2 (`305301`) duplicate `MoveEvent` (`darkknight.go:306`)**: `self.SetMotion(a, origin, back, 960, 0, 4, nowMS)` passes `dir=0` instead of `dir=8`, causing `setMotionClipped` (`actor.go:645`) to emit a `MoveEvent` at `startPt` in addition to `emitMoveScene(a, self, intPoint(self.Motion.Dest), 960, 4)`. Python emits only one `MoveEvent` (with `Dest`).

### Medium
6. **Non-deterministic `syncCooldownSlots` iteration order (`darkknight.go:59`)**: Iterated `range darkKnightSlots` (Go map) when populating `self.Cooldowns`, making insertion order (used by `Respawn` `1572` emission) non-deterministic instead of `[0, 1, 2, 10]`.
7. **`OnControl` XML fallback (`darkknight.go:137`)**: `rowInt(..., 0)` did not fall back to `buff.EffectType` when `a.Catalog` is nil.

---

## Fixes Applied

All fixes applied strictly within `server-go/internal/domain/tanks/darkknight.go` and `server-go/internal/domain/tanks/darkknight_parity_test.go`:
1. **`syncCooldownSlots`**: iterate deterministic slice `[]int{0, 1, 2, 10}`.
2. **`OnDamage`**: restored `OnDamage` to call `self.RemoveBuffByTemplate(a, 305202, nowMS)` when `hit.Applied && hit.Result.HPLoss != nil && hit.Result.HPLoss.Sign() > 0` (shield-only hits do not break stealth).
3. **`OnControl`**: pass `buff.EffectType` as fallback to `rowInt` when catalog row is absent.
4. **`dartHit`**: fixed pierce decay loop from `len(proj.Hits)-1` to `len(proj.HitsGen)-1`.
5. **`Cast`**:
   - Restored `if slot != 1 { self.RemoveBuffByTemplate(a, 305202, nowMS) }` after snapshotting `pen` and before computing `power`.
   - Added `!tgt.IsAreaTargetable(a, nowMS)` in slot 2 cone target filtering to match `enemies(self, area=True)`.
   - Changed `SetMotion(..., 960, 0, 4, nowMS)` to `SetMotion(..., 960, 8, 4, nowMS)` in slot 2 so only the single `Dest` `MoveEvent` is emitted.
6. **`darkknight_parity_test.go`**:
   - Restored Python-oracle assertions in `TestDarkKnightSlot0RejectStealthCDRPoisonSpaceStealthAndRChannel` (casting R breaks E stealth `305202` and starts slot 1 CDR cooldown; Space does NOT hit `358902`-stealthed enemies).
   - Added comprehensive parity tests covering: `OnDamage` stealth break (HP loss vs shield absorption), R dart pierce 50% damage decay across multiple targets, R interrupt on stun/silence/death (plus E stealth CD on death), Space single `MoveEvent` + building exclusion (`20006`/`20017`), `dark_warning` `305221` ticks, poison stacking (1→2→3) & 30% wound pool, and `ShiftAll` pause/resume mid-channel & mid-poison.

---

## Shared-File Issues

- **None discovered for DarkKnight's own kit.**
  - Note on `piercingStep` (`server-go/internal/domain/tanks/factory.go:469`): `piercingStep` populates `proj.HitsGen` rather than `proj.Hits`; `darkknight.go` has been updated to read `len(proj.HitsGen)`. No shared-file edit needed.
  - Note on `guild_combat.go:685`: checks `len(proj.Hits) > 0` (pre-existing shared pattern outside DarkKnight scope; left untouched per edit boundary).

---

## Known Python Bugs (ADR-0005)

1. **`_poison` / `Cast` slot 2 `pen` snapshot applied to DoT & Space ticks**: `DarkKnightActions.attr_bonus` applies `self.impact_pen` regardless of school (though all DarkKnight hits are `'physical'`), and `pen = D('.25')` from `305201` is snapshotted onto `dot['pen']` and `cast['pen']` for the entire 3s poison / 5s Space DoT duration even after stealth breaks. Ported faithfully to Go.
2. **`305100` / `305411` hit radius**: `piercing_step` uses fixed `contact_radius=36` rather than XML `iWidth=48` (`radius=24`). Ported faithfully to Go (`36.0`).
3. **`dark_poison` lacks `self.alive` / `self.generation` guard**: Poison continues ticking even if DarkKnight dies or respawns. Ported faithfully to Go.

---

## Skill Description vs Python Discrepancies

1. **`[305101]` 惩罚 / `[305401]` Passive / `[305411]` vs `BuffTemplate 305110..305112`**:
   - XML `305101` `szDesc` says basic attack applies 1% max HP physical DoT and 30% healing reduction (stacking up to 3, `szDesc2` says "at 3 stacks"); `305411` `szDesc` says "10% healing & shield reduction" per stack; `BuffTemplate 305110/305111/305112` define `-10%/-20%/-30%` on `nTypeParam=21`.
   - Python (`darkknight_actions.py:110-111`, `tank_actions.py:215-218, 818-845`) excludes `305110..305112` from `attr_bonus`, always applies visual buff `305112` from stack 1, enforces a flat non-stacking 30% healing reduction in `restore_hp` (matching the VN note), does NOT reduce shields (`add_shield`), and triggers `_poison` on basic attacks (`305100`), Space (`305301`), and R darts (`305411`).
2. **`[305201]` 黑暗骑士 (E, slot 1)**:
   - XML `szDesc2` and `BuffTemplate 305201` (`nTypeParam=33, fEffectValA=0.5`) reference an attack-speed buff (`33`), which Python does not read in `fire_interval` (attribute `10`).
   - Python adds periodic stealth warning ticks (`305221` to enemies within `480px` at `+1s..+4s`) and breaks stealth immediately on casting any other skill (`slot != 1`), taking HP loss (`on_damage`), or dying (`interrupt`).
3. **`[305301]` 毒镖风暴 (Space, slot 2)**:
   - `BuffTemplate 305314` has `nTypeParam=21, fEffectValA=-0.5` (-50% healing/shield), whereas XML `szDesc`/VN note says 30% healing reduction. Python excludes `305314` from `attr_bonus` and applies the shared 30% `poison_wound` in `restore_hp`, while also stacking `_poison` on hit.
   - XML says "本技能对建筑无效" (invalid on buildings); Python only filters `target.info.get('npc_template') in (20006, 20017)` (summon towers).
4. **`[305401]` / `[305411]` 黑暗之名 (R, slot 10)**:
   - XML `iWidth=48` vs Python `piercing_step(..., contact_radius=36)`.
   - Python marks `305411` darts with `through_walls=True` (not stated in XML) and breaks E stealth (`305202`) when casting R.
