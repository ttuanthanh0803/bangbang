# Tank Parity Report: Kaneki (`10000076`)

- **Tank**: `kaneki` (`tank_id=10000076`, key=`tank_kaneki`, class=`KanekiActions`)
- **Python oracle**: [`server/domain/actions/kaneki_actions.py`](file:///opt/project/BangBang_Offline/server/domain/actions/kaneki_actions.py)
- **Go implementation**: [`server-go/internal/domain/tanks/kaneki.go`](file:///opt/project/BangBang_Offline/server-go/internal/domain/tanks/kaneki.go)
- **Go tests**: [`server-go/internal/domain/tanks/kaneki_parity_test.go`](file:///opt/project/BangBang_Offline/server-go/internal/domain/tanks/kaneki_parity_test.go)

## Function Parity Table

| Python (`KanekiActions`) | Go (`KanekiBehavior`) | Status | Notes |
|---|---|---|---|
| `SLOTS` | `kanekiSlots` | `match` | `{0: 350100, 1: 350201, 2: 350301, 10: 350401}` |
| `__init__` | `newKanekiBehavior` | `match` | `rCount=2`, `rNextCharge=0`, `passiveReadyAt=0`, empty `hitCaps` |
| `_cooldown` | `CooldownPacket`, `emitCD` | `match` | `S1572` `<IBbQQI` with raw `CooldownEnd(slot)` and `rCount`/`rNextCharge` for slot 10 |
| `on_spawn` | `OnSpawn` | `match` | Registers `&rNextCharge, &passiveReadyAt`, clears `hitCaps` & `passiveReadyAt`, applies `350101` |
| `limit_hit` | `LimitHit` | `diff` | Missing `opts.ResolvedDamage != nil` bypass and `a.CurrentFlight` fallback when `opts.BulletID == 0` |
| `_proc` | `proc` | `match` | 100ms ICD (`passiveReadyAt`), generation/alive guard, applies `350111` + `350112` |
| `update` | `Update` | `match` | Refills `rCount` up to 2 via `SkillCooldown(a, 10000, -1)`, prunes non-live `hitCaps` |
| `_e_hit` | `HandleFlight` hit callback | `diff` | `DamageOptions` omits `SourceGeneration: proj.SourceGeneration, HasSourceGen: true` |
| `_flight` | `HandleFlight` | `match` | Handles `350211`, expires on dead/wrong-gen caster, `piercingStep(..., pierce=false, 36.0)` |
| `_event('kaneki_regen')` | `queueRegen` | `match` | 10 ticks @ 500ms, 5% missing HP, guarded by `Alive`, `Generation`, `BuffVersion(350301)` |
| `cast` | `Cast` | `diff` | Slot 10 cone loop pre-filters `inCone` in `coneEnemyTargets` instead of inside loop |
| — | `SetBorrowedMode`, `HandlesSlot0Cast`, `syncRCharge`, `syncCooldownSlots` | `extra-in-go` | Required by Go `Arena`/`KakashiBehavior` interfaces |

## Go-vs-Python Findings

### Medium
1. **`LimitHit` missing `ResolvedDamage` bypass and `CurrentFlight` fallback** ([`kaneki.go:135-166`](file:///opt/project/BangBang_Offline/server-go/internal/domain/tanks/kaneki.go#L135-L166)):
   - Python (`tank_actions.py:1227-1228`) only calls `target.limit_hit(key, amount, now)` when `resolved_damage is None`. Go `actor.go:2610` calls `LimitHit` unconditionally; `KanekiBehavior.LimitHit` should guard `if opts.ResolvedDamage != nil` and return `amount` unchanged.
   - Python (`battle_runtime.py:568-570`) sets `damage_context = flight.get('attack_key', (owner, order))` for all flight events. In Go, custom `HandleFlight` handlers using `dealSchoolDamage` leave `opts.BulletID == 0` while `a.DamageContextID == 0` inside `Step()`. Falling back to `kanekiCapKey{kind: kanekiCapBullet, id: a.CurrentFlight.ID}` when `!opts.Reflected && opts.BulletID == 0 && a.CurrentFlight != nil && src != nil && a.CurrentFlight.OwnerID == src.ID` ensures multi-hit custom projectiles share the 5% cap.

### Low
2. **R cone AoE loop re-entrancy** ([`kaneki.go:323`](file:///opt/project/BangBang_Offline/server-go/internal/domain/tanks/kaneki.go#L323)):
   - Python (`kaneki_actions.py:148-150`) iterates `enemies(self, area=True)` and checks `in_cone(target.position_at(now), start, dest, 408, 60)` per target inside the loop. Go used `coneEnemyTargets(...)`, which evaluates `inCone` up front before earlier hits' `OnDamage`/`OnDeath` hooks run. Switching to `areaEnemyTargets(a, self, start, -1, nowMS)` + in-loop `inCone` check matches Python.
3. **`HandleFlight` `DamageOptions` missing `SourceGeneration`** ([`kaneki.go:220-224`](file:///opt/project/BangBang_Offline/server-go/internal/domain/tanks/kaneki.go#L220-L224)):
   - Add `SourceGeneration: proj.SourceGeneration, HasSourceGen: true` to match `FlightStep` and `BorrowedE.damage`.

## Fixes Applied

1. Update `KanekiBehavior.LimitHit` in `kaneki.go`:
   - Return `amount` early when `opts.ResolvedDamage != nil`.
   - Add fallback key `kanekiCapKey{kind: kanekiCapBullet, id: a.CurrentFlight.ID}` when `!opts.Reflected && opts.BulletID == 0 && a.CurrentFlight != nil && src != nil && a.CurrentFlight.OwnerID == src.ID`.
2. Update `KanekiBehavior.HandleFlight` in `kaneki.go`:
   - Pass `SourceGeneration: proj.SourceGeneration, HasSourceGen: true` in `arena.DamageOptions`.
3. Update `KanekiBehavior.Cast` (slot 10) in `kaneki.go`:
   - Iterate `areaEnemyTargets(a, self, start, -1, nowMS)` and check `inCone(tgt.PositionAt(nowMS), start, dest, 408, 60)` inside the loop.
4. Expand `kaneki_parity_test.go` with edge-case tests for passive 100ms ICD on multi-target R + 5-stack cap, E 3-stack slow cap & through-walls hit, `LimitHit` with `CurrentFlight` / `ResolvedDamage` / pruning, death/respawn lifecycle, `ShiftAll` on R charge timer, and low-HP self-cost floor.

## Shared-File Issues (deferred to Phase 3)

1. **`server-go/internal/domain/arena/arena.go:908-914` (`Arena.Step`)**: Queued non-flight callbacks (`ev.fn(a, ev.dueMS)`) do not set `a.ActiveCaster` / `a.DamageContextID` (unlike `battle_runtime.py:566-570`), so multiple hits inside a single queued event have `a.DamageContextID == 0` and cannot share one `LimitHit` cap.
2. **`server-go/internal/domain/arena/actor.go:2887-2916` (`TankActor.Shoot`)**: Simultaneous pellets from one shot do not share an `attack_key` (`tank_actions.py:1546-1559`), so multi-pellet projectiles use separate `BulletID`s in `LimitHit`.
3. **`server-go/internal/domain/arena/actor.go:2610` (`TankActor.Damage`)**: Invokes `target.Behavior.LimitHit` even when `opts.ResolvedDamage != nil` (Python `tank_actions.py:1227-1228` skips `limit_hit` when `resolved_damage is not None`).
4. **`server-go/internal/domain/tanks/kakashi.go:789-791` (`KakashiBehavior.HandleFlight`)**: Passes `refunding=false` to `beginDonorRun`/`endDonorRun`, whereas Python `borrowed_e.py:218-240` runs `_event` (`flight`) with `refunding=True` (gating borrowed Kaneki E's 1500ms CD refund via `before[1]` shrink-only check).

## Known Python Bugs (ADR-0005)

- None in `kaneki_actions.py`.

## Skill Description vs Python Discrepancies

1. **Passive (`350101` / `350111` / `350112`) & R passive text (`350401`)**:
   - `SkillTemplate[350101]` states +5% move speed and +10% healing received per stack (5s, max 5 stacks); `SkillTemplate[350401]` passive text and `BuffTemplate[350112]` (`fEffectValA=0.1, iStackAdd=0.1`) state +10% move speed per stack; `BuffTemplate[350101].szBuffDesc` says 3s.
   - Python (`tank_actions.py:488-489`, `kaneki_actions.py:45-49`) and Go (`actor.go:1226-1229`, `kaneki.go:168-174`) implement +5% move speed per stack (`350112`, max +25%) and +10% healing received per stack (`350111`, max +50%), 5s duration, with a 100ms internal cooldown (`passive_ready_at`).
2. **E (`350201` / `BuffTemplate[350215]`)**:
   - `SkillTemplate[350201]` describes pursuing enemies in the specified direction ("追击指定方向上的敌人"), whereas Python & Go fire a wall-piercing projectile (`350211`) without moving Kaneki.
   - `BuffTemplate[350215].szBuffDesc` says 2s slow, while `SkillTemplate[350201]` and `BuffTemplate[350215].iPersistTime=2500` specify 2.5s (used by Python & Go).
3. **Space (`350301`)**:
   - `SkillTemplate[350301].szDesc` states "every 1s restore 10% of lost HP" and caps single hits at 5% MaxHP, while `szDesc2` says 10% MaxHP cap. `BuffTemplate[350301]` has `iCoolTime=500, fFixParam=0.05`. Python & Go implement 10 ticks of 5% missing HP every 500ms and cap single logical hits at 5% MaxHP (`350302`).
