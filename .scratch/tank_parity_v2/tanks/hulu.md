# Parity Review: hulu (`10000037`, `HuluActions`)

- **Python oracle:** `server/domain/actions/hulu_actions.py`
- **Go implementation:** `server-go/internal/domain/tanks/hulu.go`
- **Go parity tests:** `server-go/internal/domain/tanks/hulu_parity_test.go`
- **Tank ID:** `10000037` (`Hồ Lô`, `nBullet=311100`, `nSkill1=311201`, `nSkill2=311301`, `nSkill3=311101`, `nSkill4=311401`)

---

## Function Parity Table

| Python Symbol | Go Symbol | Status | Notes |
|---|---|---|---|
| `SLOTS` | `huluSlots` | `match` | `{0: 311100, 1: 311201, 2: 311301, 10: 311401}` |
| `HuluActions._cooldown` | `HuluBehavior.CooldownPacket` | `match` | Encodes `1572` with `count=-1`, `nextCharge=0`, `ownerID=self.ID` |
| `HuluActions.on_spawn` | `HuluBehavior.OnSpawn` | `match` | Applies buff `311101` and schedules `hulu_passive` at `now + 3000` |
| `HuluActions._event('hulu_passive')` | `HuluBehavior.queuePassive` | `diff` | Logic matches (3000ms loop, radius 360, `0.5 * iEgAtk`), except `RestoreHP` passes `cur` instead of `tgt` as `src` (changing `S1605` `CreditID`) |
| `HuluActions._area` | `HuluBehavior.applyArea` | `diff` | Radius 264, `0.5 * iEgAtk`, `min(550, end - now)` for `311312`/`311313`; `RestoreHP` passes `self` instead of `tgt` as `src`, and `endMS` wasn't shifted under `ShiftAll` |
| `HuluActions._event('hulu_area')` | `HuluBehavior.queueArea` | `diff` | Captures raw `endMS` `int64` instead of a `Deadline` registered in `ShiftDeadlines`; `ShiftAll` causes premature area termination |
| `HuluActions._event('hulu_convert')` | `HuluBehavior.Cast` (slot 1 closure) | `diff` | Emits duplicate `SceneUpdate.Shields` `ValueEvent` when `conv == origRem` because `RemoveBuffByTemplate` already emits one in `actor.go` |
| `HuluActions.cast` (slot 0, 1, 2, 10) | `HuluBehavior.Cast` | `diff` | Slot 0/1/2 validation & CD match; slot 10 `SpawnSummon` leaves `NPCTemplateID=0`, does not clone `self.Stats`, and runs `OnSpawn` before setting `Stats`/`HP`/`LastSpeed`/`EncodeSpawnObject` |
| `HuluTurret.__init__` | `HuluBehavior.Cast` (slot 10) + `huluTurretBehavior.OnSpawn` | `diff` | Missing `NPCTemplateID=20017`, `self.Stats` clone, `passiveReadyAt`, and pre-`ApplyBuff` initialization |
| `HuluTurret.snapshot` | `EncodeSpawnObject` in `huluTurretBehavior.OnSpawn` | `diff` | Previously emitted *after* `OnSpawn` (`S1558` buffs arrived before `S1556` spawn) |
| `HuluTurret.sync_speed` | *(handled in `actor.go`)* | `diff` | `OnSpawn` called `applyBuffIDs` while `LastSpeed != 0`, triggering `SyncSpeed` -> `S1554` + `S1560` (`AcctID=0`). Also `actor.go:SyncSpeed` has no NPC/behavior bypass |
| `HuluTurret._set_motion` / `move_destination` | *(missing `PositionOverride` / shared `actor.go`)* | `diff` | `huluTurretBehavior` lacked `PositionOverride`; shared `actor.go` `MoveDestination`/`SetMotion` do not block displacement on turrets |
| `HuluTurret.on_spawn` | `huluTurretBehavior.OnSpawn` | `diff` | Missing `passiveReadyAt = now + 1000`, `RegisterDeadline`, and `queueTick` was scheduled after `queueReveal` |
| `HuluTurret.commit_hp` | `huluTurretBehavior.OnDeath` | `match` | Emits `SceneUpdate.Removed` with `self.ID` on death |
| `HuluTurret._respawn` | *(none)* | `diff` | Shared `actor.go`/`arena.go` keeps dead summon tombstones in `a.actors` instead of popping after 2000ms |
| `HuluTurret.taunt_attack` | *(missing `TauntAttack`)* | `missing-in-go` | `huluTurretBehavior` did not implement `TauntAttack(a, target, nowMS)` (`wolf.go` `tauntAttackProvider`), and `queueTick` did not check `passiveReadyAt` |
| `HuluTurret._event('turret_reveal')` | `huluTurretBehavior.queueReveal` | `match` | Every 250ms while alive, applies `311422` to enemies within `<= 480` |
| `HuluTurret._event('turret_tick')` | `huluTurretBehavior.queueTick` | `diff` | Missing `passiveReadyAt` gate (`dueMS >= passiveReadyAt`) and `SkillID: 311411` on `Damage` |

---

## Go-vs-Python Findings

### High
1. **Turret `NPCTemplateID` is `0` instead of `20017` (`hulu.go:177-202`):**
   `arena.SpawnSummon` does not populate `TankActor.NPCTemplateID`, and `hulu.go` never sets `summon.NPCTemplateID = 20017`. This breaks cross-package checks in `bots/profiles_ai01_20.go:630` (bot turret placement avoidance), `tanks/elsa.go:460` (0.25x building damage), and `tanks/darkknight.go:297` (excluded building target).
2. **Turret spawn order & `SyncSpeed` corruption in `OnSpawn` (`hulu.go:177-202`, `252-259`):**
   `a.SpawnSummon` invokes `huluTurretBehavior.OnSpawn` inside `a.AddActor` *before* `hulu.go` sets `summon.MaxHP`, `summon.HP`, `summon.Stats`, `summon.LastSpeed = 0`, `summon.LastInterval = 1000`, and emits `EncodeSpawnObject`. Consequently:
   - `S1558` (`311421`, `311431`) is emitted before `S1556` (`EncodeSpawnObject`), reversing Python's `[turret.snapshot(now)] + turret.on_spawn(now)`.
   - `applyBuffIDs` calls `SyncSpeed` while `LastSpeed` is still Hulu's base speed (`250`) and `Stats["iSpeed"]` is `"250"`, and subsequent `SyncSpeed` calls after `Stats["iSpeed"]="0"` emit spurious `S1554` (`EncodeStopMove`) and `S1560` (`AcctID=0`).
   - `summon.Stats` uses `Catalog.TankStats(10000037, level, 0)` instead of cloning `self.Stats`, losing `TankStrength`/crystal/guild/booster stats on non-overridden keys.
3. **Space (`311301`) `queueArea` `endMS` unshifted on `Arena.ShiftAll` (`hulu.go:173, 223-238`):**
   `queueArea` captures `endMS := nowMS + 4000` as a raw `int64` instead of a registered/shifted `arena.Deadline`. When `Arena.ShiftAll(deltaMS)` shifts `a.pending` events by `deltaMS`, `dueMS` advances by `deltaMS` while `endMS` remains stale, causing `dur = endMS - dueMS <= 0` and premature `RemoveObject`.
4. **Turret missing `TauntAttack` and `passiveReadyAt` cooldown (`hulu.go:240-348`):**
   Python `HuluTurret.taunt_attack` implements forced basic attacks when taunted by Wolf (`wolf.go:423-424` `tauntAttackProvider`) and shares a `1000ms` `passive_ready_at` cooldown with `turret_tick`. Go `huluTurretBehavior` omitted `TauntAttack` and `passiveReadyAt`, so taunted turrets never fired at Wolf and `turret_tick` ignored `passiveReadyAt`.

### Medium
5. **Turret lacks `PositionOverride` (`hulu.go:240-259`):**
   Adding `PositionOverride(int64) (geometry.Point, bool)` keeps `turret.PositionAt(nowMS)` pinned to `spawn` (matching `HuluTurret.move_destination` / `_set_motion`), though full displacement-packet immunity also requires `actor.go` hooks (see Shared-File Issues).
6. **Duplicate `SceneUpdate.Shields` event on full E shield conversion (`hulu.go:158-164`):**
   When `conv == origRem`, `tgt.RemoveBuffByTemplate(ar, 311201, dueMS)` already appends a `Shields` `ValueEvent` inside `actor.go`, and line 161 appended a second one. In Python, only `hulu_convert` emits `shield_packet`.
7. **`RestoreHP` `src` argument changes `S1605` `CreditID` (`hulu.go:67, 214`):**
   Python `target.restore_hp(...)` sets `S1605` `CreditID = target.id` (since `damage_credit` is `None`). Go `queuePassive` and `applyArea` pass `cur`/`self` as `src` to `RestoreHP`, setting `CreditID = hulu.ID` on healed allies. Passing `tgt` matches Python `target.restore_hp`.

### Low
8. **`OnSpawn` queue order (`hulu.go:257-258`):**
   Python `HuluTurret.on_spawn` queues `turret_tick` (`+1000`) before `turret_reveal` (`+250`). Reordering `t.queueTick` before `t.queueReveal` preserves exact heap sequence parity.
9. **Turret `DamageOptions.SkillID` and `SourceGeneration` (`hulu.go:334-337`):**
   Pass `SkillID: 311411`, `SourceGeneration: cur.Generation`, `HasSourceGen: true` on turret laser damage.
10. **`AddBuffShield` fallback duration (`hulu.go:167`):**
    Pass `6000, false` instead of `0, false` so `311201` still uses `6000ms` if `Catalog == nil` (XML `iPersistTime=6000` still takes precedence when `Catalog != nil`).

---

## Fixes Applied

1. **Cloned `self.Stats`, set `NPCTemplateID=20017`, and initialized turret inside `huluTurretBehavior.OnSpawn` (`hulu.go`):**
   - Cloned `self.Stats` before overriding `iAttack`, `iEgAtk`, `iArmor`, `iEgArmor`, `iCentesis`, `iEgCtsis`, `iHp`, `iSpeed`, `iFireInterv`, `nFireRange`.
   - Inside `huluTurretBehavior.OnSpawn`: set `self.NPCTemplateID = 20017`, `self.Stats`, `self.MaxHP`, `self.HP`, `self.LastSpeed = 0`, `self.LastInterval = 1000`, `t.selfID`, `t.spawn`, registered `t.passiveReadyAt` (`nowMS + 1000`), emitted `EncodeSpawnObject` (S1556) **before** `applyBuffIDs(..., 311421, 311431)` (S1558), and queued `t.queueTick` before `t.queueReveal`. This eliminates spurious `S1554`/`S1560`/`50353` emissions on spawn and fixes bot/Elsa/DarkKnight `20017` checks.
2. **Implemented `ShiftDeadlines` and `huluAreaState` for Space (`311301`) (`hulu.go`):**
   - Replaced raw captured `endMS` with `*huluAreaState` holding `end arena.Deadline`, tracked in `HuluBehavior.areas` and shifted via `HuluBehavior.ShiftDeadlines(deltaMS int64)`, cleaning up finished entries when the area expires.
3. **Implemented `TauntAttack`, `passiveReadyAt` ICD, `PositionOverride`, `SkillID: 311411`, and `bullets=false` wall checks on `huluTurretBehavior` (`hulu.go`):**
   - `TauntAttack(a, target, nowMS)` satisfies `wolf.go` `tauntAttackProvider` and shares `passiveReadyAt` (`nowMS + 1000`) with `queueTick`.
   - `PositionOverride` keeps `PositionAt(nowMS)` pinned to `t.spawn`.
   - Laser `Damage` includes `SkillID: 311411`, `SourceGeneration: self.Generation`, `HasSourceGen: true`.
4. **Eliminated duplicate `SceneUpdate.Shields` event on full E shield conversion (`hulu.go`):**
   - Appended `SceneUpdate.Shields` in `hulu_convert` only when `conv.Cmp(origRem) != 0`, since `RemoveBuffByTemplate` already emits `SceneUpdate.Shields` when removing an active shield.
5. **Aligned `RestoreHP` `src` (`tgt`), `AddBuffShield` fallback (`6000, false`), and deterministic `syncCooldownSlots` iteration (`hulu.go`):**
   - Passed `tgt` as `src` in `queuePassive` and `applyArea` so `S1605` `CreditID == tgt.ID` matches Python `target.restore_hp`.
   - Iterated `[0, 1, 2, 10]` deterministically in `syncCooldownSlots`.
6. **Added comprehensive parity regression tests (`server-go/internal/domain/tanks/hulu_parity_test.go`):**
   - `TestHuluBehaviorCapabilitiesAndCrystalCDR`
   - `TestHuluPassiveHealAndEShieldConversionAndBreak`
   - `TestHuluSpaceAreaHealingBuffsAndShiftAll`
   - `TestHuluTurretSpawnStatsRevealSlowTauntAttackAndExpiry`
   - Verified with `gofmt -l`, `go build ./internal/domain/tanks`, and `go test -v ./internal/domain/tanks/hulu_parity_test.go ./internal/domain/tanks/golden_diff_test.go -run 'TestHulu'` (all 4 passed). Note: package-wide `go test ./internal/domain/tanks` encountered a transient compile error in sibling `hulk_parity_test.go:264` (`shiftMS * time.Millisecond`) left untouched per strict file-edit boundary.

---

## Shared-File Issues (Deferred to Phase 3 — Not Edited)

1. **`server-go/internal/domain/arena/actor.go` (`TankActor.SyncSpeed`, lines 1729–1779):**
   `SyncSpeed` does not delegate to `Behavior` or skip NPCs (`HuluTurret.sync_speed` in Python returns `[]`). If a turret's `FireIntervalMS` or `Speed` changes dynamically, `SyncSpeed` emits `S1560` with `AcctID=0`.
2. **`server-go/internal/domain/arena/actor.go` (`TankActor.MoveDestination` lines 519–524, `TankActor.SetMotion` lines 610–657):**
   Neither method checks a behavior hook for stationary turrets (`HuluTurret.move_destination` returns `start` and `_set_motion` pins `position = spawn`), allowing external pull/knockback skills to mutate `t.Position` / `t.Motion` and emit `MoveEvent`s on turrets.
3. **`server-go/internal/domain/arena/actor.go` (`handleDeath` lines 2085–2103) / `arena.go` (`SpawnSummon`):**
   Dead summon tombstones remain in `a.actors` until match end rather than being removed silently from `actors` after `2000ms` (or once unreferenced) like `HuluTurret._respawn`.
4. **`server-go/internal/domain/arena/actor.go` (`removeBuff` lines 1695–1699 & `RemoveBuffByTemplate` lines 477–482):**
   `removeBuff` emits a `SceneUpdate.Shields` `ValueEvent` when removing a buff with an active shield, whereas Python `TankActions.remove_buff` does not (only `unbuff` and `hulu_convert` emit `shield_packet`).

---

## Known Python Bugs (ADR-0005)

- None identified in `server/domain/actions/hulu_actions.py`. (Note: in `HuluTurret.taunt_attack`, target acquisition checks `not a.is_untargetable()`, whereas the resulting 48px-radius laser hit loop damages any living enemy along `start -> dest` without re-checking `is_untargetable()`. Ported faithfully in Go.)

---

## Skill Description vs Python Discrepancies (`xml_discrepancies`)

1. **Passive `化生术` (`[311101]` / `[311111]` vs `[311401]`):**
   `SkillTemplate_table.xml` `[311101]` and `[311111]` `szDesc` state heals every **4 seconds** ("每隔4秒") with `iRange=480`, `iFlyRange=480`, whereas `[311401]` passive `szDesc` states every **3 seconds** ("每隔3秒") and `BuffTemplate_table.xml` `[311101]` has `iCoolTime=3000`. Python heals every `3000ms` within radius `360`.
2. **R Turret HP (`[311401]` `依样画葫`):**
   XML `szDesc` states the turret has **100%** of Hulu's HP ("拥有葫芦100%的生命"), whereas Python creates `HuluTurret` with `iHp = self.max_hp * D('.5')` (**50%**).
3. **R Turret Slow Cap (`[311401]` / `[311412]`):**
   XML `szDesc` states the slow stacks up to **50%** ("最多叠加至50%"), whereas `BuffTemplate_table.xml` `[311412]` defines `fEffectValA=-0.25`, `iStackCount=5`, `iStackAdd=-0.05` (max **45%** slow at 5 stacks), which Python and Go both apply.
4. **R Turret HP Drain (`[311431]` `炮塔每秒失去生命`):**
   XML `szBuffDesc` states it loses **10%** max HP per second ("每秒失去10%的生命上限"), whereas XML `fFixParam=-0.02` and Python drain **2%** max HP per second on ticks 1–9 and set HP to `0` at tick 10 (10s max lifetime).
