# Parity Review Report: Kurumi (`tank_kurumi`, `10000095`)

- **Python Oracle**: `server/domain/actions/kurumi_actions.py` (`KurumiActions`, `KurumiClone`)
- **Go Implementation**: `server-go/internal/domain/tanks/kurumi.go` (`KurumiBehavior`, `kurumiCloneBehavior`)
- **Go Tests**: `server-go/internal/domain/tanks/kurumi_parity_test.go`
- **External References Checked**: `server/domain/battle/battle_runtime.py`, `server/domain/battle/battle_entry.py`, `server/domain/battle/borrowed_e.py`, `server/domain/battle/borrowed_e_rules.py`, `server/domain/battle/kakashi_borrowing.py`, `server/domain/battle/tank_actions.py`, `server/domain/battle/melee_common.py`, `server/domain/actions/hulu_actions.py`, `server/domain/bots/bot_ai.py`, `server/domain/bots/bot_ai14.py`, `server/domain/bots/bot_elite.py`, `data/xmlpack/{TankBaseTemplate,SkillTemplate,BuffTemplate,EffectTemplate,PropsTemplate,TankUpTemplate}_table.xml`.

---

## 1. Function Parity Table

| Python Symbol | Go Symbol | Status | Notes |
|---|---|---|---|
| `SLOTS` | `kurumiSlots` | `match` | `{0: 370100, 1: 370201, 2: 370301, 10: 370401}` |
| `KurumiActions.__init__` | `NewKurumiBehavior` / `KurumiBehavior` | `match` | `ready`, `comboCount`, `comboUntil` |
| `KurumiActions._basic` | `KurumiBehavior.basicID` | `match` | Priority `370207 -> 370220`, `370203 -> 370210`, `370204 -> 370211`, else `370100` |
| `KurumiActions._cooldown` | `KurumiBehavior.CooldownPacket` / `emitCD` | `match` | S1579 if `changed && self.ID == 1`, else S1572 |
| `KurumiActions.on_spawn` | `KurumiBehavior.OnSpawn` | `diff` | `syncCooldownSlots` iterated Go map `kurumiSlots`; fixed to ordered slice |
| `KurumiActions.remove_buff` | `KurumiBehavior.RemoveBuff` | `match` | Emits changed slot-0 CD when `370203` or `370207` removed on non-NPC |
| `KurumiActions._speed` | `KurumiBehavior.SpeedOverride` | `match` | Returns `0` while `ready != nil` |
| `KurumiActions.blocked` | `KurumiBehavior.Blocked` | `match` | Blocks all actions while `ready != nil` |
| `KurumiActions.interrupt` | `KurumiBehavior.Interrupt` | `match` | Clears `ready`, emits `S1583 (self.ID, 370301)`, calls `SyncSpeed` |
| `KurumiActions.on_control` | `KurumiBehavior.OnControl` | `match` | Interrupts `ready` on `nEffectType` in `(30, 35, 66)` |
| `KurumiActions._refund` | `KurumiBehavior.refund` | `match` | Refunds 500ms on slot 1 when alive, same generation, `CooldownEnd(1) > nowMS` |
| `KurumiActions.on_bullet_hit` | `KurumiBehavior.OnBulletHit` | `match` | Refunds on `370100` hit using `SourceGeneration` |
| `KurumiActions._beam` | `KurumiBehavior.beam` | `match` | Water-wall clip, strip width 48, `2.25x` (`4.5x` for `370220`), `2.09x` heal, `370221` slow, combo update |
| `KurumiActions._flight` | `KurumiBehavior.HandleFlight` / `stepField` | `diff` | `stepField` captured raw unshifted `endMS` instead of registered `arena.Deadline` (breaks under `ShiftAll`) |
| `KurumiActions._event` | Inline closures + `stepField` | `diff` | See `stepField` `Deadline` above |
| `KurumiActions.cast` | `KurumiBehavior.Cast` | `diff` | Slot 1 (`E`) passed `dir=0` to `SetMotion` and `emitMoveScene`, emitting duplicate `MoveEvent`s with `Direction=0` instead of 1 `MoveEvent` with `Direction=8` |
| `KurumiClone.__init__` | `kurumiCloneBehavior.OnSpawn` | `diff` | Missing `NPCTemplateID = 370402`; `LastSpeed`/`LastInterval` not updated to `150`/`1000` before `ApplyBuff(370404)` |
| `KurumiClone.snapshot` | `kurumiCloneBehavior.OnSpawn` (`EncodeSpawnObject`) | `match` | Template `370402`, 35B `S1556` |
| `KurumiClone.sync_speed` | *(no Go hook)* | `diff` | Shared `actor.go` `SyncSpeed` has no NPC suppression hook (shared issue); initial `S1560` avoided by setting `LastSpeed=150, LastInterval=1000` |
| `KurumiClone.on_spawn` | `kurumiCloneBehavior.OnSpawn` | `diff` | Missing `NPCTemplateID = 370402` and `selfID` initialization |
| `KurumiClone._refund` | `kurumiCloneBehavior.OnBulletHit` / `beam` | `match` | Delegates to owner with `ownerGen` |
| `KurumiClone.limit_hit` | `kurumiCloneBehavior.LimitHit` | `match` | `quantize(amount * 2)` |
| `KurumiClone.commit_hp` | `kurumiCloneBehavior.OnDeath` | `diff` | `370411` skill scene was queued into shared `a.scene` alongside `HP=0`/`Removed` instead of emitted prior to `HP=0`/`Removed` |
| `KurumiClone.taunt_mobile` / `taunt_attack` | *(missing)* | `missing-in-go` | Missing `TauntMobile() bool` and `TauntAttack(a, target, nowMS)` for Wolf taunt (`314303`) |
| `KurumiClone._event` (`kurumi_ai`, `kurumi_clone_end`, `kurumi_clone_explode`) | `kurumiCloneBehavior.stepAI` + closures | `diff` | `stepAI` lacked clone `observable()` check (`TeamVisible` skips NPCs), and emitted duplicate `MoveEvent`s with `Direction=0` |

---

## 2. Go-vs-Python Findings

### High
1. **Missing `TauntMobile` and `TauntAttack` on `kurumiCloneBehavior`** (`kurumi.go:19-160`, `kurumi_actions.py:302, 356`):
   - `wolf.go:17-22, 385, 424` inspects `TauntMobile() bool` and `TauntAttack(a *arena.Arena, target *arena.TankActor, nowMS int64)` when Wolf's taunt (`314303`) targets an NPC. Without them, Kurumi's clone is neither pulled by Wolf nor forced to basic-attack Wolf.
2. **`kurumiCloneBehavior.stepAI` omits self-visibility (`observable`)** (`kurumi.go:111`, `kurumi_actions.py:404-409`):
   - Python checks `observable(self.arena, self, a, now) or team_visible(self.arena, self, a, now)`. Go only checked `ar.TeamVisible(cl, cand, dueMS)`, which skips all `IsNPC` actors (`arena.go:520`). When owner Kurumi is dead, >960px away, or occluded by a wall, the clone cannot target enemies standing directly beside it. Also `observable` checks stealth (`26` without `32`), map-40 `600px` cap, wall line-of-sight excluding `MapActorRect`, and excludes non-turret/non-base `IsMapObject`s.
3. **`stepField` captures unshifted raw `endMS int64`** (`kurumi.go:366, 373-387`):
   - `Arena.ShiftAll(deltaMS)` shifts `a.pending[i].dueMS`, but `endMS` captured by value in `stepField`'s closure was never registered as an `arena.Deadline`. Any pause/shift (`ShiftAll`) causes `dueMS >= endMS` to prematurely terminate the Space field (`370301`).

### Medium
4. **`kurumiCloneBehavior` leaves `NPCTemplateID == 0`** (`kurumi.go:30-68, 497-512`, `kurumi_actions.py:175`):
   - `SummonConfig` lacks `NPCTemplateID`, and `OnSpawn` never set `self.NPCTemplateID = 370402`, breaking PK reconnect snapshots (`pk_runtime.go:1035`), bot `NPCTarget` classification (`profiles_ai01_20.go:306`), battle-level death rewards (`actor.go:2065`), and other kits' `NPCTemplateID == 0` filters.
5. **Duplicate `MoveEvent` with wrong `Direction=0` in `slot == 1` dash and `kurumiCloneBehavior.stepAI`** (`kurumi.go:124-127, 133, 451-455`):
   - Passing `dir=0` to `SetMotion` makes `actor.go:645` emit a `MoveEvent` at `startPt`, and `emitMoveScene` emits a second `MoveEvent` at `Dest` with `Direction=0`. Python `combat_protocol.move_event` emits a single `MoveEvent` at `Dest` with `Direction=8` (and `Direction=8, Kind=5` for stop).
6. **Bogus `S1560` packets (`AcctID=0`) emitted on clone spawn** (`kurumi.go:32-37, 60`, `kurumi_actions.py:329-330`):
   - `NewTankActor` sets `LastSpeed=170, LastInterval=500` from base Kurumi stats before `OnSpawn` swaps `self.Stats` (`iSpeed=150, iFireInterv=1000`) and applies `370404`, triggering `SyncSpeed` to emit `S1560`. Updating `LastSpeed=150, LastInterval=1000` in `OnSpawn` eliminates the spawn-time mismatch.
7. **`kurumiCloneBehavior.OnDeath` batches `370411` skill visual in the same `1564` scene update as `HP=0`/`Removed`** (`kurumi.go:82`, `kurumi_actions.py:349-353`):
   - Python explicitly inserts `scene(skills=(370411,))` prior to `HP=0` and `Removed` so the client EffectLayer resolves the live caster before removal. Emitting `EncodeSceneUpdate` directly in `OnDeath` guarantees the skill scene packet precedes `a.scene` (`HP=0`, `Removed`).

### Low
8. **`syncCooldownSlots` iterates Go map `kurumiSlots`** (`kurumi.go:199`):
   - Replaced with ordered slice `[]int{0, 1, 2, 10}`.

---

## 3. Fixes Applied

Applied in `server-go/internal/domain/tanks/kurumi.go`, with regression coverage added in `server-go/internal/domain/tanks/kurumi_parity_test.go`:
1. Implemented `TauntMobile() bool` and `TauntAttack(a *arena.Arena, target *arena.TankActor, nowMS int64)` on `*kurumiCloneBehavior` (storing `selfID int` in `OnSpawn`) and routed `stepAI` attacks through `TauntAttack`.
2. Added `kurumiCloneObservable` in `stepAI` matching Python `observable(...) or team_visible(...)` (960px / 600px on map 40, stealth check `26 && !32`, wall LoS excluding `MapActorRect`, excluding non-turret/non-base `IsMapObject`).
3. Replaced raw `endMS int64` in `stepField` with a registered `*arena.Deadline` (`a.RegisterDeadline(fieldEnd)`) so `Arena.ShiftAll` shifts the Space field expiry properly.
4. Set `self.NPCTemplateID = 370402`, `self.LastSpeed = 150`, `self.LastInterval = 1000`, and cloned `maxHP`/`hp` via `kurumiCloneDec` in `kurumiCloneBehavior.OnSpawn` (and snapshotted `maxHPSnap`/`hpSnap` in `Cast` slot 10).
5. Passed `dir = 8` to `SetMotion` and emitted single `MoveEvent`s with `Direction: 8` for E dash (`Kind: 4`) and clone AI movement (`Kind: 3` and `Kind: 5`).
6. Emitted `EncodeSceneUpdate` with `Skills: [370411]` in `kurumiCloneBehavior.OnDeath` so it precedes `HP=0` and `Removed`.
7. Iterated ordered slice `[]int{0, 1, 2, 10}` in `syncCooldownSlots`.

Verification:
- `gofmt -w` / `gofmt -l` on `kurumi.go` and `kurumi_parity_test.go`: clean.
- `go build ./internal/domain/tanks`: pass.
- `go test -v -run "TestKurumi|TestGoldenDiffM6/kurumi" ./internal/domain/tanks/`: blocked at `tanks_test` package compile solely by unrelated sibling test files mid-edit in the parallel batch (`laclongquan_parity_test.go`, `legolas_parity_test.go`); zero errors in `kurumi.go` or `kurumi_parity_test.go`.

---

## 4. Shared-File Issues (Deferred to Phase 3)

1. `server-go/internal/domain/tanks/kit_helpers.go:52`: `emitMoveScene` hardcodes `Direction: 0` instead of `Direction: 8` (`combat_protocol.move_event` always uses `8`).
2. `server-go/internal/domain/arena/arena.go:172`: `SummonConfig` does not have an `NPCTemplateID int` field.
3. `server-go/internal/domain/arena/actor.go:1729`: `TankActor.SyncSpeed` has no behavior hook to suppress `S1560` on NPC summons (`KurumiClone.sync_speed` returns `[]` in Python, so if an enemy slows a clone, Go `SyncSpeed` still emits `S1560` with `AcctID=0`).
4. `server-go/internal/domain/arena/actor.go:3549`: `executeCast` removes `358902` and `510501` after a successful cast, whereas Python `tank_actions.py:1912` also removes `30105`.

---

## 5. Known Python Bugs (ADR-0005)

1. **3rd E crit uses `2 *` raw damage + `critical_display=True` (`kurumi_actions.py:93, 97`)**: Buff `370209` is cosmetic/unused, and crystal crit can still roll on top of the `2x` raw multiplier.
2. **`kurumi_spawn` ignores caster death/respawn during the 500ms delay (`kurumi_actions.py:166-185`)**: A clone still spawns if Kurumi died within the 500ms cast delay (though `source_generation` blocks cross-generation E buffs/refunds).
3. **E-empowered beams (`370210`/`370211`/`370220`) trigger `_refund` per hit (`kurumi_actions.py:100`)**: Each enemy hit by an E beam refunds 0.5s of E cooldown, even though XML passive/EffectTemplate `370101` is attached to normal basic `370100`.

---

## 6. Skill Description vs Python Discrepancies

1. **`[370201]` Building damage reduction**: XML `szDesc` ("对建筑造成的伤害降低50%") and `EffectTemplate 370210/370211/370220` (`nBuildingAmend=50`) specify 50% reduced damage vs buildings; Python deals full damage to buildings.
2. **`[370100]` `iBurstHarm=80`**: `EffectTemplate 370100` specifies `iBurstHarm=80`, unused in Python.
3. **`[370201]` 3rd E guaranteed critical**: XML states the 3rd E shot is a guaranteed crit ("必定暴击"); Python doubles raw damage (`* 2`) and sets `critical_display=True` rather than suppressing/forcing the crit roll.
4. **`[370401]` Passive cooldown refund scope**: XML states basic attacks ("普通攻击", `370101` chained from `370100`) reduce E cooldown by 0.5s; Python also refunds 0.5s per target hit on E beams (`370210`, `370211`, `370220`).
5. **`[370401]` Clone inherited stats**: XML specifies 100% HP and 50% attack ("继承本体100%的生命值、50%的攻击力"); Python halves both `iAttack` and `iEgAtk` (`* D('.5')`), copies 100% of armor/penetration stats, and overrides `iSpeed=150`, `iFireInterv=1000`, `nFireRange=432`.
6. **`[370301]` Field deployment delay**: XML states 0.7s (`iLifeTime=700`); because of `iReadyTime=50`, Python deploys the field at `now + 750ms`.
