# Tank Parity Review — Phoenix (`tank_phoenix`, ID `10000059`)

- **Python oracle**: `server/domain/actions/phoenix_actions.py` (`PhoenixActions`)
- **Go implementation**: `server-go/internal/domain/tanks/phoenix.go` (`PhoenixBehavior`)
- **Go tests**: `server-go/internal/domain/tanks/phoenix_parity_test.go`
- **Cross-file references**:
  - `server/domain/battle/tank_actions.py:301` (`334212` projectile block), `:829` (`334111` 30% wound), `:1067` (`334252` 50% damage reduction), `:1123` (`334313` 50% damage reduction toward caster)
  - `server-go/internal/domain/arena/actor.go:1001` (`334212`), `:1944` (`334111`), `:2278` (`334252`), `:2377` (`334313`)
  - `server/domain/battle/borrowed_e_rules.py` & `server-go/internal/domain/tanks/borrowed_e_rules.go:52` (`10000059: DisabledPassives: ["_burn"]`)
  - `server/domain/bots/bot_ai10.py` & `server/domain/bots/bot_elite.py:63` (`334212`)

---

## Function Parity Table

| Python (`PhoenixActions`) | Go (`PhoenixBehavior`) | Status | Notes |
|---|---|---|---|
| `SLOTS` / `__init__` | `phoenixSlots` / `NewPhoenixBehavior` | `diff` | Missing `borrowed` flag and `trails` deadline tracking for `ShiftAll` |
| — | `HandlesSlot0Cast` | `extra-in-go` | Required by `TankActor.executeCast` to prevent default physical basic fallback |
| — | `Init` | `extra-in-go` | Registers `eSecondUntil` with `Arena.Deadlines` |
| — | `SetBorrowedMode` | `missing-in-go` | Needed by Kakashi borrowed E (`borrowed_e_rules.go:52`) to disable `_burn` & suppress donor CD emits |
| — | `ShiftDeadlines` | `missing-in-go` | Needed to shift dynamic trail end/hit deadlines and borrowed `eSecondUntil` on `ShiftAll` |
| `_cooldown` | `CooldownPacket` / `emitCD` | `diff` | `emitCD` skips all emissions when `a.ActiveCaster == self`, dropping `S1579`/`S1572` in `Update` and `S1579` in 2nd-E `Cast` |
| `on_spawn` | `OnSpawn` | `diff` | Iterated `range phoenixSlots` map in non-deterministic order instead of ordered `[0, 1, 2, 10]` |
| `_speed` | `SpeedOverride` | `match` | Returns `(0, true)` while `egg != nil || dash != nil` |
| `blocked` | `Blocked` | `match` | Blocks `attack`/`move` while `egg != nil || dash != nil`; allows `skill:2` during dash/stun per `Cast` |
| `_burn` | `burn` | `diff` | Must no-op when `t.borrowed == true` |
| `_hurt` | `hurt` | `match` | Energy damage + `_burn` if target survives |
| `_end_dash` | `endDash` | `diff` | `emitMoveScene` emits `Direction: 0` instead of `8`, breaking wire format and `ImmediatePositions` `S1554` conversion |
| `_end_egg` | `endEgg` | `match` | Removes `334306` object, buffs `334301/334303/334304/334305/334307`; heals 5x MaxHP, resets E/R CDs, stuns enemies <=288px (`334332`) on success; applies `334321` on fail |
| `on_shield_break` | `OnShieldBreak` | `match` | Calls `endEgg(..., success=false)` when `shieldID == "334304"` |
| `interrupt` | `Interrupt` | `match` | Calls `endDash`; if `!self.Alive`, calls `endEgg(false)` and clears `eSecondUntil` |
| `update` | `Update` | `diff` | `emitCD` drops `S1579`+`S1572` on `eSecondUntil` expiry because `Arena.Step` sets `a.ActiveCaster = actor`; also prune expired `trailHits` |
| `_event('phoenix_burn')` | `stepBurn` | `match` | Checks target alive, generation, `BuffVersion(334111)`, deals 3% MaxHP periodic energy damage every 1000ms up to `mark.end` |
| `_event('phoenix_dash')` | `stepDash` | `match` | Checks `t.dash == dash`, `Alive`, `Motion`, swept `ActorContact(..., 60.0)`, grants 3s recast on 1st cast |
| `_event('phoenix_trail_create')` | `Cast` case 1 queue | `match` | Queued at offsets `144..dur` before `stepDash` so final trail precedes `endDash` at same tick |
| `_event('phoenix_trail')` | `stepTrail` | `diff` | Uses unshifted `int64` `endMS` and `trailHits[key]` instead of `arena.Deadline`, breaking under `ShiftAll` |
| `_event('phoenix_egg')` | `Cast` case 2 queue | `match` | 5 ticks at `500..2500ms`, 88% energy periodic + `334312`/`334313` in <=288px; index 5 checks `334304` shield > 0 before `unbuff` |
| `cast` | `Cast` | `diff` | Second-E `emitCD(..., true)` dropped due to `a.ActiveCaster == self`; `MoveEvent(Kind: 3)` uses `emitMoveScene` with `Direction: 0` instead of `8` |

---

## Go-vs-Python Findings

### High Severity
1. **`emitCD` suppresses `S1579` and `S1572` inside `Update` and 2nd-E `Cast` (`phoenix.go:77-80, 236-237, 281`)**:
   - `emitCD` starts with `if a.ActiveCaster == self { return }`.
   - `Arena.Step` (`arena.go:926`) sets `a.ActiveCaster = actor` (with `CurrentSlot = -1`, `DamageContextID = 0`) around `actor.Update(a, nowMS)`. Consequently, when `eSecondUntil` expires in `PhoenixBehavior.Update`, BOTH `t.emitCD(a, self, 1, true, nowMS)` (`S1579`) and `t.emitCD(a, self, 1, false, nowMS)` (`S1572`) are silently dropped.
   - Similarly, in `Cast` case 1 when `second == true`, `t.emitCD(a, self, 1, true, nowMS)` (`S1579` for actor 1 / `S1572` for others) is dropped because `executeCast` sets `a.ActiveCaster = t`, and `executeCast` only emits `CooldownPacket` (`S1572`), never `S1579`.
2. **Flame trail `endMS` and `trailHits` are unshifted `int64` values (`phoenix.go:44, 306, 420-444`)**:
   - `Arena.ShiftAll(deltaMS)` shifts `a.pending` event timestamps (`dueMS`), but `stepTrail` captures a raw `int64` `endMS` (`dueMS + 3000`) and `t.trailHits` stores raw `int64` values (`dueMS + 1000`). Pausing and resuming during an active flame trail causes `dueMS < endMS` to evaluate false prematurely (terminating the 3s trail after 1 tick) and desynchronizes the 1000ms per-target hit throttle.
   - Additionally, when borrowed by Kakashi, `t.eSecondUntil` is never registered in `a.Deadlines` via `Init`/`OnSpawn`, so `ShiftDeadlines` must shift `t.eSecondUntil` when `t.borrowed` is true.
3. **Missing `SetBorrowedMode(bool)` for Kakashi borrowed E (`borrowed_e_rules.go:52`)**:
   - `borrowed_e_rules.go:52` disables `_burn` (`10000059: DisabledPassives: ["_burn"]`), and `kakashi.go:1122-1124` invokes `SetBorrowedMode(true)` on `arena.BorrowableBehavior`. Because `PhoenixBehavior` does not implement `SetBorrowedMode`, Kakashi borrowing Phoenix E still applies passive burn (`334111`/`334112` + 3% MaxHP DoT) and emits Phoenix's own slot-1 cooldown packets.

### Medium Severity
4. **`MoveEvent` in `endDash` and `Cast` case 1 emits `Direction: 0` instead of `Direction: 8` (`phoenix.go:187, 321`)**:
   - Both call `emitMoveScene` (`kit_helpers.go:52-60`), which leaves `MoveEvent.Direction = 0` instead of `8`. Python `move_event` always encodes `direction = 8`, and `ImmediatePositions` (`packets.go:1120`) specifically requires `Kind == 5 && Direction == 8 && Speed == 0` to convert `endDash`'s `MoveEvent` into `S1554` (`NotifyStopMove`).
5. **Non-deterministic map iteration in `OnSpawn` (`phoenix.go:94`)**:
   - `for s, sk := range phoenixSlots` populates `self.Cooldowns` (`OrderedMap`) in randomized Go map order instead of deterministic `[0, 1, 2, 10]` order.

### Low Severity
6. **`trailHits` map never pruned in `Update` (`phoenix.go:232-239`)**:
   - Python `update` (`phoenix_actions.py:118`) prunes expired `trail_hits` entries (`v['end'] > now`); Go leaves stale entries in `t.trailHits`.

---

## Fixes Applied

Applied in `server-go/internal/domain/tanks/phoenix.go` and verified in `server-go/internal/domain/tanks/phoenix_parity_test.go`:
1. Added `borrowed bool` and `SetBorrowedMode(borrowed bool)` to `PhoenixBehavior`; skipped `burn` and `emitCD` when `t.borrowed` is true, and guarded `Init`/`OnSpawn` when `t.borrowed` is true.
2. Fixed `emitCD` suppression condition from `a.ActiveCaster == self` to `a.ActiveCaster == self && !changed && a.CurrentSlot == slot && a.DamageContextID != 0`, so `changed == true` (`S1579`) in 2nd-E `Cast` and both `S1579`/`S1572` in `Update` emit properly while preserving single `S1572` emission at the end of `executeCast`.
3. Replaced `int64` trail end/hit timestamps with `arena.Deadline` (`phoenixTrail` tracked in `trails map[uint32]*phoenixTrail` and `trailHits map[arena.ActorGenKey]*arena.Deadline`), pruned expired `trailHits` in `Update`, and implemented `ShiftDeadlines(deltaMS int64)` to shift `trails`, `trailHits`, and (when `t.borrowed`) `eSecondUntil` without double-shifting `Deadlines`-registered fields.
4. Emitted `arena.MoveEvent` with `Direction: 8` directly in `endDash` (`Kind: 5, Speed: 0`) and `Cast` case 1 (`Kind: 3, Speed: 600`).
5. Iterated `[0, 1, 2, 10]` in fixed order in `OnSpawn`.

---

## Shared-File Issues (deferred to Phase 3)

- `server-go/internal/domain/tanks/kit_helpers.go:52-60` (`emitMoveScene`): `emitMoveScene` constructs `arena.MoveEvent` without setting `Direction: 8`, whereas Python `combat_protocol.py:32-33` (`move_event`) always packs `direction = 8` and `ImmediatePositions` (`packets.go:1120`) requires `Direction == 8` to convert `Kind == 5` stops into `S1554`. Any tank calling `emitMoveScene` is affected (worked around locally in `phoenix.go` without modifying `kit_helpers.go`).

---

## Known Python Bugs (ADR-0005)

1. `_burn` passes `{'nEffectType': '201'}` to `target.reject_buff(...)` even though `334111` has `nEffectType=60` in XML (`334112` has `201`). Go preserves this in `phoenix.go:122`.
2. `phoenix_dash` grants the 3s recast (`334232`) whenever `actor_contact` succeeds, even if the target is `damage_immune` and takes `0` damage (despite XML stating "若碰撞到敌人造成伤害则此技能在3秒内可再次使用"). Go preserves this.
3. `trail_hits` throttles hits per `(target.id, target.generation)` globally across all flame trails rather than per trail object (`phoenix_actions.py:186-188`). Go preserves this.
4. `self.burns` entries are never deleted when expired (`phoenix_actions.py:44-59`). Go preserves this (only pruning `trailHits` like Python line 118).
5. On 2nd E cast (`second == True`), `self.cooldowns[1]` is left unchanged even if `self.cooldowns[1] <= now` (possible with >50% CDR). Go preserves this.

---

## Skill Description vs Python Discrepancies

1. **Skill `334011` (`烈焰灼烧`) vs `334041` (`烈焰冲击`) ASPD slow**: `334011` `szDesc` states `-25%` attack speed ("攻速降低25%"), whereas `334041` `szDesc` and `BuffTemplate_table.xml` (`334112`, `fEffectValA=-0.3`) state `-30%`. Python & Go use `334112` (`-30%`).
2. **`334111` healing reduction**: Python (`tank_actions.py:829`) and Go (`actor.go:1944`) include `334111` in the 30% wound/healing-reduction pool (`poison_wound`), which is not mentioned in XML `334011`/`334041` descriptions.
3. **Buff `334252` (50% damage reduction during E dash) duration**: XML `BuffTemplate_table.xml` specifies `iPersistTime=160`, whereas Python (`phoenix_actions.py:260`) and Go override it to `duration` (up to `720ms` for the full dash), matching the XML skill description ("飞行过程中...受到的伤害降低50%").
4. **Skill `334021` dash collision width**: XML `SkillTemplate` has `iSRangeParam=48`, whereas Python (`actor_contact(..., 60)`) and Go (`60.0`) use contact radius `60`.
5. **Skill `334023` (`凤舞九天` 2nd cast) description**: XML `334023` repeats the "可再次使用" text from `334021`, whereas Python and Go only grant recast on the first cast (`not cast['second']`), matching `334021` `szDesc2` ("可在短时间内释放2次").
6. **Buff `334304` (Egg shield) & `334307` duration**: XML `BuffTemplate` has `334304` `iPersistTime=2600` and `334307` `iPersistTime=3000`; Python and Go override `334304` to `duration=2500` and finish the egg at `now + 2500` (`phoenix_egg` index 5 runs before `334304` `unbuff` at the same timestamp).
7. **Egg pulse debuffs `334312`/`334313` timing**: XML `szDesc` says "进入涅槃时，会释放高热...", while Python and Go apply `334312` (`-60%` speed) and `334313` (`-50%` damage to Phoenix) on each 0.5s pulse (`500..2500ms`) rather than at `t=0`.
