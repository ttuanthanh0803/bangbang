# Logic Parity Report — Zhao Yun (`tank_zhaoyun`, `10000067`)

- **Python Oracle**: `server/domain/actions/zhaoyun_actions.py` (`ZhaoYunActions`), plus `server/domain/battle/tank_actions.py`, `server/domain/battle/melee_common.py`, `server/domain/battle/crystal_combat.py`
- **Go Implementation**: `server-go/internal/domain/tanks/zhaoyun.go` (`ZhaoYunBehavior`)
- **Go Parity Tests**: `server-go/internal/domain/tanks/zhaoyun_parity_test.go`
- **XML Reference**: `TankBaseTemplate_table.xml` (`10000067`), `SkillTemplate_table.xml` (`342100`, `342101`, `342201`, `342211`, `342301`, `342401`), `BuffTemplate_table.xml` (`50353`, `342101`–`342103`, `342120`, `342205`–`342208`, `342211`, `342304`, `342402`–`342403`), `EffectTemplate_table.xml` (`342100`–`342403`)

---

## Function Parity Table

| Python (`ZhaoYunActions`) | Go (`ZhaoYunBehavior`) | Status | Notes |
|---|---|---|---|
| `SLOTS` | `zhaoYunSlots` | `match` | `{0: 342100, 1: 342201, 2: 342301, 10: 342401}` |
| `__init__` | `NewZhaoYunBehavior`, `Init`, `HandlesSlot0Cast`, `IsReady`, `syncCharges`, `ShiftDeadlines` | `match` | `eCount=rCount=2`, `eNextCharge=rNextCharge=0`, `rageDamage=0`, deadlines registered & shifted |
| `_cooldown` | `CooldownPacket`, `emitCD` | `match` | `1572` packet `<IBbQQI` with `count` (`eCount`/`rCount`/`-1`) and `nextCharge` |
| `on_spawn` | `OnSpawn` | `match` | Resets `rageDamage = 0`, syncs charges, applies `342101` |
| `attr_bonus` | `AttrBonus` | `diff` | Go returns `0`; Python adds `+0.05 * stacks` to attr `2` (`iArmor`/`iEgArmor`) when `342102` active (total `+15%/stack` with XML `+10%/stack`) |
| `damage` | `lifesteal`, `DamageLifesteal`, `OnBulletHit` | `diff` | Go uses `0.1`/stack instead of Python `0.15`/stack; Go also returns `0` when `!Alive` and `nil` on `Reflected`/`ResolvedDamage` instead of Python's `if current:` override |
| `on_damage` | `OnDamage`, `applyChargeCDR` | `diff` | Go `applyChargeCDR` overflows excess CDR into `eCount++`/`rCount++` and carries leftover into the next charge; Python only clamps `max(now, next - 500*cnt)` and lets `update` grant at most 1 charge. Go also uses `WithPrecision(28)` instead of `a.DecCtx` (prec=60) |
| `_speed` | `SpeedOverride` | `match` | Returns `0` while `ready` or `channel` active |
| `blocked` | `Blocked` | `match` | Blocks while `ready`, `channel`, or `dash` active |
| `_stop_packets` | Inline in `Cast` | `match` | `EncodeStopMove` emitted before move/ready/speed packets; `CooldownPacket` emitted via `executeCast` |
| `interrupt` | `Interrupt` | `diff` | Go tracks and stops `t.dash.dragged` enemies' motion on ZhaoYun interrupt; Python `interrupt()` does not stop dragged targets |
| `update` | `Update` | `match` | Advances `eNextCharge`/`rNextCharge` while `<= now` (`skill_cooldown(8000)` when `< 2`), interrupts `ready` if slot 2 sealed |
| `_event` (`zhao_visual_end`) | Inline `a.Queue` in `Cast` slot 10 | `match` | Clears `rVisual` and emits `1583` (`342401`) if still same cast |
| `_event` (`zhao_dash`) | `stepDash` | `diff` | Go excludes `tgt.IsMapObject` (Python `enemies(self)` includes map objects) and re-applies `342208` at dash end (Python only applies `342208` on contact) |
| `_event` (`zhao_stab`) | Inline `a.Queue` in `Cast` slot 10 | `diff` | Go re-reads live `CombatStat("iAttack", dueMS)` per stab instead of snapshotted `cast['power']` |
| `_event` (`zhao_field`) | Inline `a.Queue` in `Cast` slot 2 | `diff` | Go deals `2.57 * iAttack` physical damage and records any `tgt.Alive` instead of Python's damage-free `342304` root + `BuffVersion` change check |
| `_event` (`zhao_pull`) | Inline `a.Queue` in `Cast` slot 2 | `diff` | Go scans `ActorsInOrder()` for late strip entrants, skips `IsMapObject`, sets `1000+estDur` `342304`, and pulls smoothly (`SetMotion` speed 1200 + `ForcedUntil`); Python pulls only `cast['targets']` via `342304` (1000ms) + `Interrupt` + instant `MoveDestination` + `StopMove` |
| `handle` | `HandleInput` | `match` | `C510` updates `channel.dest` when `aimPending` and always swallows `C510`; `C514` (`len == 8`) updates `channel.dest` |
| `cast` | `Cast` | `diff` | Go `zhaoCast` omits `power` snapshot for slot 10 (`R`); otherwise slot 0/1/2/10 validation, inter-cast CD (`1500`), charge CD (`8000` with CDR), buffs, and scene events match |

---

## Go-vs-Python Findings

### Critical
1. **Space (`342301`, slot 2) deals damage, pulls late entrants, and uses smooth `SetMotion` instead of Python's damage-free snap pull (`zhaoyun.go:502-580`)**:
   - Python (`zhaoyun_actions.py:1, 202-249`) implements a damage-free Space: `zhao_field` applies only `342304` (capturing targets whose `buff_versions[342304]` changed), and `zhao_pull` iterates only `cast['targets']`, applies `342304` (1000ms), interrupts, and snaps `position` via `MoveDestination(pos, center)` + `StopMove`.
   - Go currently deals `2.57 * iAttack` damage in `zhao_field`, captures `tgt.Alive` without checking `BuffVersion`, re-scans the strip at pull time for late entrants, filters `IsMapObject`, applies `342304` with `1000 + estDur`, and sets `SetMotion(..., 1200, 8, 1, pMS)` + `ForcedUntil`.
2. **`AttrBonus` missing `+0.05 * stacks` on `342102` (`zhaoyun.go:145-147`)**:
   - Python (`zhaoyun_actions.py:41-45`) adds `D('.05') * self.buff_stacks[342102]` to attribute `2` (`iArmor`, `iEgArmor`) on top of XML's `0.10 * stacks`, yielding `+15%` per stack (up to `+150%`). Go returns `0`, yielding only `+10%` per stack.
3. **`lifesteal` uses `0.1`/stack instead of `0.15`/stack and extra `DamageLifesteal` guards (`zhaoyun.go:149-174`)**:
   - Python (`zhaoyun_actions.py:47-55`) computes `(D('.25') if basic else D('.5')) + D('.15') * count` (`+15%` per stack of `342103`) whenever `self.alive` (and `flight['source_generation'] == self.generation`). Go uses `0.1`/stack and skips when `Reflected`/`ResolvedDamage != nil`.

### High
4. **`OnDamage` charge CDR overflows across charges (`zhaoyun.go:180-238`)**:
   - Python (`zhaoyun_actions.py:66-68`) only sets `next_charge = max(now, next_charge - 500 * count)` and emits `1572`, letting `update(now)` grant at most 1 charge without carrying leftover ms to the second charge. Go's `applyChargeCDR` immediately increments `eCount`/`rCount` and carries leftover ms into the next charge. Go also uses `apd.BaseContext.WithPrecision(28)` instead of `a.DecCtx` (prec=60) for `QuoInteger`.
5. **R (`342401`, slot 10) uses live `CombatStat` per stab instead of cast-time snapshot (`zhaoyun.go:452-454`)**:
   - Python (`zhaoyun_actions.py:184, 330`) snapshots `power` into `cast['power']` at R cast time and computes `cast['power'] * D('.5')` on each stab. Go re-queries `cur.CombatStat(ar, "iAttack", dueMS)` on every stab.
6. **E dash (`342201`, slot 1) excludes `IsMapObject`, re-applies `342208` at dash end, and stops dragged targets in `Interrupt` (`zhaoyun.go:260-273, 598, 640-645`)**:
   - Python (`zhaoyun_actions.py:141, 162-168, 89-109`) iterates `enemies(self)` (which does not exclude `map_object`), does not re-apply `342208` at dash end, and does not track or stop dragged enemies in `interrupt()`.

### Medium / Low
- None beyond the intentional divergences listed above (introduced in commits `b3c805c4` and `a4a69f4e`).

---

## Fixes Applied

All fixes will be applied strictly to `server-go/internal/domain/tanks/zhaoyun.go` and `server-go/internal/domain/tanks/zhaoyun_parity_test.go`:
1. **`AttrBonus`**: Restore `if attr == 2 && self.HasBuff(342102, nowMS)` adding `0.05 * stacks` (total `+15%` per stack on `iArmor` and `iEgArmor`).
2. **`lifesteal` & `DamageLifesteal`**: Restore `0.15` per stack of `342103`, return `nil` when `!self.Alive`, and remove the `Reflected`/`ResolvedDamage` bypass so Python's `if current:` override is matched.
3. **`OnDamage`**: Remove `applyChargeCDR` overflow/carryover; clamp `eNextCharge`/`rNextCharge` to `max64(nowMS, AtMS-500*cnt)`, sync charges, emit `1572`, and use `a.DecCtx.QuoInteger` (`prec=60`).
4. **`Cast` slot 10 (`zhao_stab`)**: Restore `power` field on `zhaoCast` and use `ch.power * 0.5` on every stab.
5. **`Cast` slot 2 (`zhao_field` & `zhao_pull`)**: Remove Space phase 1 damage, restore `BuffVersion(342304)` change check in `zhao_field`, remove late-arrival strip scan / `IsMapObject` skip / `estDur` / `SetMotion` / `ForcedUntil` in `zhao_pull`, and restore Python's `342304` (1000ms) + `Interrupt` + instant `MoveDestination` + `EncodeStopMove`.
6. **`stepDash` & `Interrupt`**: Remove `tgt.IsMapObject` exclusion in `stepDash`, remove extra `342208` re-apply at dash end, and remove `dragged` tracking/stopping in `Interrupt`.
7. **`zhaoyun_parity_test.go`**: Update tests to match the Python oracle (including exact Golden M6 vector assertions and full lifecycle/interrupt/death/respawn/`ShiftAll` coverage).

---

## Shared-File Issues (Deferred to Phase 3)

1. **`server-go/internal/domain/tanks/all_91_tanks_test.go:237-238`**:
   - `TestGoldenDiffAll81M6Tanks` currently has `if entry.TankID == 10000067 { t.Skip("ZhaoYun (10000067) Go behavior was intentionally updated beyond the legacy Python oracle; covered by zhaoyun_parity_test.go") }`.
   - After restoring 100% Python parity in `zhaoyun.go`, Phase 3 should remove lines `237-239` in `all_91_tanks_test.go` so `TestGoldenDiffAll81M6Tanks/10000067_ZhaoYunActions` runs and is verified against `testdata/golden/tanks_m6_vectors.json`.

---

## Known Python Bugs (ADR-0005)

1. **Charge CDR excess discarded at `now` (`zhaoyun_actions.py:66-68`)**: `on_damage` clamps `e_next_charge` / `r_next_charge` to `max(now, field - 500 * count)` without overflowing leftover CDR into a second charge, so any reduction past `now` grants at most 1 charge on the next `update(now)` with a full `skill_cooldown(8000)` timer for the second charge.
2. **Dragged targets not stopped when ZhaoYun is interrupted mid-dash (`zhaoyun_actions.py:89-109`)**: `ZhaoYunActions.interrupt` stops ZhaoYun's own motion but leaves already-dragged enemies' `kind=1` motion running.
3. **`zhao_pull` does not check `self.alive` or `self.generation` (`zhaoyun_actions.py:220-249`)**: If ZhaoYun dies during the 1s root before `zhao_pull` fires, `zhao_pull` still runs and pulls `cast['targets']`.
4. **E dash `actor_contact` radius (`zhaoyun_actions.py:145`)**: Uses fixed `TANK_CONTACT_RADIUS = 36` and iterates `enemies(self)` (which does not exclude `map_object`).

---

## Skill Description vs Python Discrepancies

1. **`[342101]` 血战天下 / `[342401]` Passive & `BuffTemplate 342102 / 342103`**:
   - XML `[342101]` `szDesc` and `[342401]` `szDesc` state `+10%` physical armor, energy shield, and lifesteal per stack (max 10 stacks / 100%), `BuffTemplate 342102` has `fEffectValA=0.1, iStackAdd=0.1`, and `BuffTemplate 342103` has `nTypeParam=29, fEffectValA=0.05, iStackAdd=0.05`.
   - Python (`zhaoyun_actions.py:43-44, 53-54`) adds `+0.05 * stacks` in `attr_bonus` on top of `342102` (`+15%` armor/shield per stack, max `+150%`) and computes lifesteal as `(0.25 if basic else 0.50) + 0.15 * stacks` (`+15%` lifesteal per stack, ignoring `342103`'s `nTypeParam=29` in `crystal_combat.vamp`).
2. **`[342201]` 驰骋突击 (E, Slot 1) & `BuffTemplate 342207`**:
   - XML `BuffTemplate 342207` defines `iPersistTime=5000` (5s), whereas `[342201]` `szDesc` states 3s (+5% ATK, max 5 stacks); Python passes `duration=3000`.
3. **`[342301]` 枪出如龙 (Space, Slot 2) & `EffectTemplate 342303`**:
   - XML `[342301]` `szDesc` and `EffectTemplate 342303` specify **257% physical damage** + 1s root in `480x192`, then pull to center + 1s root. Python (`zhaoyun_actions.py:1, 202-249`) intentionally makes Space **damage-free** (`zhao_field` only roots with `342304`, `zhao_pull` snaps `cast['targets']` via `MoveDestination` + `StopMove` and re-applies `342304` for 1000ms).
4. **`[342401]` 连环刺击 (R, Slot 10) & `BuffTemplate 342402 / 342403`**:
   - XML `BuffTemplate 342402` and `342403` define `iPersistTime=250`, whereas Python applies both once at cast start with `duration=1000` and removes them on stab 5 or `interrupt`.
   - Python snapshots `iAttack` into `cast['power']` at R cast start rather than re-reading live `iAttack` per stab.
